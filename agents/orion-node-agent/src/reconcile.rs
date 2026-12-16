use std::sync::Arc;
use std::time::{Duration, SystemTime};

use anyhow::Result;
use async_trait::async_trait;
use tokio::time::sleep;

use crate::domain::{
    compute_reconcile_actions, observe_all_instances, open_libvirt, DesiredInstance, InstanceState,
    ObservedState, ReconcileAction,
};
use crate::state::AgentState;
use crate::sync::{build_server_sync, delete_server_sync};

const RECONCILE_INTERVAL_SECS: u64 = 30;
const INITIAL_BACKOFF_MS: u64 = 1000;
const MAX_BACKOFF_MS: u64 = 30000;

#[async_trait]
trait ReconcileExecutor: Send + Sync {
    async fn create_instance(&self, desired: &DesiredInstance) -> Result<()>;
    async fn start_instance(&self, instance_id: &str) -> Result<()>;
    async fn stop_instance(&self, instance_id: &str) -> Result<()>;
    async fn delete_instance(&self, instance_id: &str) -> Result<()>;
}

trait InstanceObserver: Send + Sync {
    fn observe(&self) -> Result<ObservedState>;
}

struct LibvirtExecutor {
    state: AgentState,
}

#[async_trait]
impl ReconcileExecutor for LibvirtExecutor {
    async fn create_instance(&self, desired: &DesiredInstance) -> Result<()> {
        let storage_dir = self.state.storage_dir.clone();
        let req = crate::http_types::BuildServerRequest {
            server_id: desired.instance_id.clone(),
            host_id: String::new(),
            name: desired.name.clone(),
            image: crate::http_types::ImageSource {
                id: desired.image_id.clone(),
                source_path: desired.image_source_path.clone(),
                source_url: String::new(),
                checksum_sha256: String::new(),
                size_bytes: 0,
            },
            ports: vec![],
            vcpus: desired.vcpus,
            memory_mb: desired.memory_mb,
            disk_gb: desired.disk_gb,
        };

        let result =
            tokio::task::spawn_blocking(move || build_server_sync(&storage_dir, req)).await??;

        if desired.desired_state == InstanceState::Stopped && result.status == "running" {
            let conn = open_libvirt()?;
            if let Ok(domain) = virt::domain::Domain::lookup_by_name(&conn, &result.domain_name) {
                let _ = domain.shutdown();
            }
        }

        Ok(())
    }

    async fn start_instance(&self, instance_id: &str) -> Result<()> {
        let conn = open_libvirt()?;
        if let Ok(domain) = virt::domain::Domain::lookup_by_name(&conn, instance_id) {
            if domain.is_active().unwrap_or(false) {
                return Ok(());
            }
            domain.create()?;
        }
        Ok(())
    }

    async fn stop_instance(&self, instance_id: &str) -> Result<()> {
        let conn = open_libvirt()?;
        if let Ok(domain) = virt::domain::Domain::lookup_by_name(&conn, instance_id) {
            if !domain.is_active().unwrap_or(false) {
                return Ok(());
            }
            domain.shutdown()?;
            for _ in 0..30 {
                if !domain.is_active().unwrap_or(false) {
                    return Ok(());
                }
                sleep(Duration::from_secs(1)).await;
            }
        }
        Ok(())
    }

    async fn delete_instance(&self, instance_id: &str) -> Result<()> {
        let storage_dir = self.state.storage_dir.clone();
        let instance_id = instance_id.to_string();
        tokio::task::spawn_blocking(move || delete_server_sync(&storage_dir, &instance_id))
            .await??;
        Ok(())
    }
}

struct LibvirtObserver;

impl InstanceObserver for LibvirtObserver {
    fn observe(&self) -> Result<ObservedState> {
        let conn = open_libvirt()?;
        observe_all_instances(&conn)
    }
}

pub struct Reconciler {
    state: AgentState,
    executor: Arc<dyn ReconcileExecutor>,
    observer: Arc<dyn InstanceObserver>,
}

impl Reconciler {
    pub fn new(state: AgentState) -> Self {
        Self {
            executor: Arc::new(LibvirtExecutor {
                state: state.clone(),
            }),
            observer: Arc::new(LibvirtObserver),
            state,
        }
    }

    #[cfg(test)]
    fn with_deps(
        state: AgentState,
        executor: Arc<dyn ReconcileExecutor>,
        observer: Arc<dyn InstanceObserver>,
    ) -> Self {
        Self {
            state,
            executor,
            observer,
        }
    }

    pub async fn run(&self) {
        tracing::info!("starting reconciler loop");
        let mut backoff_ms = INITIAL_BACKOFF_MS;

        loop {
            if !self.state.can_reconcile() {
                {
                    let status = self.state.reconcile_status.read();
                    if status.circuit_open {
                        tracing::warn!(
                            "circuit breaker open, waiting for cooldown; consecutive_errors={}",
                            status.consecutive_errors
                        );
                    }
                }
                sleep(Duration::from_secs(5)).await;
                continue;
            }

            match self.reconcile_once().await {
                Ok(()) => {
                    backoff_ms = INITIAL_BACKOFF_MS;
                    sleep(Duration::from_secs(RECONCILE_INTERVAL_SECS)).await;
                }
                Err(e) => {
                    tracing::error!(error = %e, "reconciliation failed");
                    self.state.record_reconcile_error();
                    let jitter_bound = (backoff_ms / 4).max(1);
                    let jitter = SystemTime::now()
                        .duration_since(SystemTime::UNIX_EPOCH)
                        .map(|duration| duration.subsec_millis() as u64 % jitter_bound)
                        .unwrap_or(0);
                    sleep(Duration::from_millis(backoff_ms + jitter)).await;
                    backoff_ms = (backoff_ms * 2).min(MAX_BACKOFF_MS);
                }
            }
        }
    }

    async fn reconcile_once(&self) -> Result<()> {
        let desired = self.state.get_desired_state();
        tracing::debug!(
            generation = desired.generation,
            instances = desired.instances.len(),
            "reconciling desired state"
        );

        let observed = self.observer.observe()?;
        tracing::debug!(
            observed_instances = observed.instances.len(),
            "observed state from libvirt"
        );

        let actions = compute_reconcile_actions(&desired, &observed);
        let mut applied = 0;
        let mut first_error = None;

        for action in &actions {
            match action {
                ReconcileAction::Create { instance } => {
                    tracing::info!(instance_id = %instance.instance_id, "creating instance");
                    if let Err(e) = self.executor.create_instance(instance).await {
                        tracing::error!(error = %e, instance_id = %instance.instance_id, "failed to create instance");
                        first_error.get_or_insert(e);
                    } else {
                        applied += 1;
                    }
                }
                ReconcileAction::Start { instance_id } => {
                    tracing::info!(instance_id = %instance_id, "starting instance");
                    if let Err(e) = self.executor.start_instance(instance_id).await {
                        tracing::error!(error = %e, instance_id = %instance_id, "failed to start instance");
                        first_error.get_or_insert(e);
                    } else {
                        applied += 1;
                    }
                }
                ReconcileAction::Stop { instance_id } => {
                    tracing::info!(instance_id = %instance_id, "stopping instance");
                    if let Err(e) = self.executor.stop_instance(instance_id).await {
                        tracing::error!(error = %e, instance_id = %instance_id, "failed to stop instance");
                        first_error.get_or_insert(e);
                    } else {
                        applied += 1;
                    }
                }
                ReconcileAction::Delete { instance_id } => {
                    tracing::info!(instance_id = %instance_id, "deleting instance");
                    if let Err(e) = self.executor.delete_instance(instance_id).await {
                        tracing::error!(error = %e, instance_id = %instance_id, "failed to delete instance");
                        first_error.get_or_insert(e);
                    } else {
                        applied += 1;
                    }
                }
                ReconcileAction::NoAction => {
                    tracing::debug!("no reconcile actions needed");
                }
            }
        }

        tracing::info!(applied_actions = applied, "reconciliation complete");
        if let Some(error) = first_error {
            return Err(error);
        }
        self.state.record_reconcile_success();
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::domain::{DesiredState, ObservedInstance, ObservedState};
    use parking_lot::Mutex;
    use std::sync::atomic::{AtomicUsize, Ordering};

    #[derive(Default)]
    struct RecordingExecutor {
        events: Mutex<Vec<String>>,
        fail_on: Mutex<Option<String>>,
    }

    impl RecordingExecutor {
        fn with_failure(event: &str) -> Self {
            Self {
                events: Mutex::new(Vec::new()),
                fail_on: Mutex::new(Some(event.to_string())),
            }
        }

        fn record(&self, event: String) -> Result<()> {
            let should_fail = self
                .fail_on
                .lock()
                .as_ref()
                .map(|needle| !needle.is_empty() && event.contains(needle))
                .unwrap_or(false);
            self.events.lock().push(event.clone());
            if should_fail {
                return Err(anyhow::anyhow!("executor failure for {event}"));
            }
            Ok(())
        }

        fn events(&self) -> Vec<String> {
            self.events.lock().clone()
        }
    }

    #[async_trait]
    impl ReconcileExecutor for RecordingExecutor {
        async fn create_instance(&self, desired: &DesiredInstance) -> Result<()> {
            self.record(format!("create:{}", desired.instance_id))
        }

        async fn start_instance(&self, instance_id: &str) -> Result<()> {
            self.record(format!("start:{instance_id}"))
        }

        async fn stop_instance(&self, instance_id: &str) -> Result<()> {
            self.record(format!("stop:{instance_id}"))
        }

        async fn delete_instance(&self, instance_id: &str) -> Result<()> {
            self.record(format!("delete:{instance_id}"))
        }
    }

    struct StaticObserver {
        observed: ObservedState,
        error: Option<String>,
        calls: AtomicUsize,
    }

    impl StaticObserver {
        fn new(observed: ObservedState) -> Self {
            Self {
                observed,
                error: None,
                calls: AtomicUsize::new(0),
            }
        }

        fn failing(error: &str) -> Self {
            Self {
                observed: ObservedState::default(),
                error: Some(error.to_string()),
                calls: AtomicUsize::new(0),
            }
        }

        fn calls(&self) -> usize {
            self.calls.load(Ordering::SeqCst)
        }
    }

    impl InstanceObserver for StaticObserver {
        fn observe(&self) -> Result<ObservedState> {
            self.calls.fetch_add(1, Ordering::SeqCst);
            match &self.error {
                Some(error) => Err(anyhow::anyhow!(error.clone())),
                None => Ok(self.observed.clone()),
            }
        }
    }

    fn temp_state(tag: &str) -> AgentState {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-reconcile-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        std::fs::create_dir_all(&dir).expect("create temp dir");
        AgentState::new(dir)
    }

    fn desired_inst(instance_id: &str, state: InstanceState) -> DesiredInstance {
        DesiredInstance {
            instance_id: instance_id.to_string(),
            name: format!("name-{instance_id}"),
            vcpus: 1,
            memory_mb: 256,
            disk_gb: 4,
            image_id: "img".to_string(),
            image_source_path: String::new(),
            desired_state: state,
            generation: 1,
        }
    }

    fn observed_inst(instance_id: &str, status: InstanceState) -> ObservedInstance {
        ObservedInstance {
            instance_id: instance_id.to_string(),
            name: format!("name-{instance_id}"),
            status,
            vcpus: 1,
            memory_mb: 256,
            disk_gb: 0,
            domain_name: instance_id.to_string(),
            generation: 0,
        }
    }

    fn desired_state(instances: &[(&str, InstanceState)]) -> DesiredState {
        let mut state = DesiredState {
            instances: Default::default(),
            generation: 1,
        };
        for (id, instance_state) in instances {
            state
                .instances
                .insert((*id).to_string(), desired_inst(id, *instance_state));
        }
        state
    }

    fn observed_state(instances: &[(&str, InstanceState)]) -> ObservedState {
        let mut state = ObservedState::default();
        for (id, status) in instances {
            state
                .instances
                .insert((*id).to_string(), observed_inst(id, *status));
        }
        state
    }

    fn reconciler(
        state: &AgentState,
        executor: Arc<RecordingExecutor>,
        observer: Arc<StaticObserver>,
    ) -> Reconciler {
        Reconciler::with_deps(state.clone(), executor, observer)
    }

    #[tokio::test]
    async fn reconcile_records_success_when_converged() {
        let state = temp_state("converged");
        state.update_desired_state(desired_state(&[("inst-1", InstanceState::Running)]));
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::new(observed_state(&[(
            "inst-1",
            InstanceState::Running,
        )])));

        reconciler(&state, executor.clone(), observer.clone())
            .reconcile_once()
            .await
            .expect("converged reconcile");

        assert!(executor.events().is_empty());
        assert_eq!(observer.calls(), 1);
        assert!(state.last_reconcile_at.read().is_some());
        assert!(state.reconcile_status.read().last_success_at.is_some());
        assert_eq!(state.reconcile_status.read().consecutive_errors, 0);
    }

    #[tokio::test]
    async fn reconcile_creates_missing_instances() {
        let state = temp_state("create");
        state.update_desired_state(desired_state(&[("inst-1", InstanceState::Running)]));
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::new(ObservedState::default()));

        reconciler(&state, executor.clone(), observer)
            .reconcile_once()
            .await
            .expect("create reconcile");

        assert_eq!(executor.events(), vec!["create:inst-1".to_string()]);
    }

    #[tokio::test]
    async fn reconcile_starts_and_stops_instances() {
        let state = temp_state("start-stop");
        state.update_desired_state(desired_state(&[
            ("inst-1", InstanceState::Running),
            ("inst-2", InstanceState::Stopped),
        ]));
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::new(observed_state(&[
            ("inst-1", InstanceState::Stopped),
            ("inst-2", InstanceState::Running),
        ])));

        reconciler(&state, executor.clone(), observer)
            .reconcile_once()
            .await
            .expect("start and stop reconcile");

        let events = executor.events();
        assert!(events.contains(&"start:inst-1".to_string()));
        assert!(events.contains(&"stop:inst-2".to_string()));
        assert_eq!(events.len(), 2);
    }

    #[tokio::test]
    async fn reconcile_deletes_orphaned_instances() {
        let state = temp_state("delete");
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::new(observed_state(&[(
            "orphan",
            InstanceState::Running,
        )])));

        reconciler(&state, executor.clone(), observer)
            .reconcile_once()
            .await
            .expect("delete reconcile");

        assert_eq!(executor.events(), vec!["delete:orphan".to_string()]);
    }

    #[tokio::test]
    async fn reconcile_reports_first_error_and_keeps_applying_actions() {
        let state = temp_state("failure");
        state.update_desired_state(desired_state(&[("inst-1", InstanceState::Running)]));
        let executor = Arc::new(RecordingExecutor::with_failure("create:inst-1"));
        let observer = Arc::new(StaticObserver::new(observed_state(&[(
            "orphan",
            InstanceState::Running,
        )])));

        let error = reconciler(&state, executor.clone(), observer)
            .reconcile_once()
            .await
            .expect_err("create failure is reported");

        assert!(error.to_string().contains("create:inst-1"));
        let events = executor.events();
        assert!(events.contains(&"create:inst-1".to_string()));
        assert!(
            events.contains(&"delete:orphan".to_string()),
            "remaining actions must still be applied"
        );
        assert!(state.reconcile_status.read().last_success_at.is_none());
    }

    #[tokio::test]
    async fn reconcile_propagates_observer_errors() {
        let state = temp_state("observe-error");
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::failing("libvirt unavailable"));

        let error = reconciler(&state, executor.clone(), observer)
            .reconcile_once()
            .await
            .expect_err("observer failure is reported");

        assert!(error.to_string().contains("libvirt unavailable"));
        assert!(executor.events().is_empty());
        assert!(state.reconcile_status.read().last_success_at.is_none());
    }

    #[tokio::test]
    async fn run_records_errors_until_circuit_opens() {
        let state = temp_state("run-errors");
        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::failing("libvirt unavailable"));
        let reconciler = Arc::new(reconciler(&state, executor.clone(), observer.clone()));

        let handle = tokio::spawn(async move { reconciler.run().await });
        let deadline = tokio::time::Instant::now() + Duration::from_secs(5);
        while state.reconcile_status.read().consecutive_errors == 0 {
            assert!(
                tokio::time::Instant::now() < deadline,
                "reconciler did not record an error in time"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        handle.abort();

        assert!(observer.calls() >= 1);
        assert!(executor.events().is_empty());
    }

    #[tokio::test]
    async fn run_skips_work_while_circuit_is_open() {
        let state = temp_state("run-circuit");
        for _ in 0..5 {
            state.record_reconcile_error();
        }
        assert!(!state.can_reconcile());

        let executor = Arc::new(RecordingExecutor::default());
        let observer = Arc::new(StaticObserver::new(ObservedState::default()));
        let reconciler = Arc::new(reconciler(&state, executor.clone(), observer.clone()));

        let handle = tokio::spawn(async move { reconciler.run().await });
        tokio::time::sleep(Duration::from_millis(100)).await;
        handle.abort();

        assert_eq!(observer.calls(), 0);
        assert!(executor.events().is_empty());
    }
}
