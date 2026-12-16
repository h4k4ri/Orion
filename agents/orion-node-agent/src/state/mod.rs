use std::collections::HashSet;
use std::fs;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Instant;

use parking_lot::{Mutex, RwLock};

use crate::domain::{DesiredState, ReconcileStatus};

#[derive(Clone)]
pub struct AgentState {
    pub host_id: Arc<String>,
    pub storage_dir: Arc<PathBuf>,
    pub libvirt_healthy: Arc<RwLock<bool>>,
    pub last_reconcile_at: Arc<RwLock<Option<chrono::DateTime<chrono::Utc>>>>,
    processed_commands: Arc<Mutex<HashSet<String>>>,
    pub desired_state: Arc<RwLock<DesiredState>>,
    pub reconcile_status: Arc<RwLock<ReconcileStatus>>,
    pub last_heartbeat_at: Arc<RwLock<Option<Instant>>>,
    pub agent_ready: Arc<RwLock<bool>>,
}

impl AgentState {
    pub fn new(storage_dir: PathBuf) -> Self {
        let processed_path = storage_dir.join("processed_commands.json");
        let processed_commands = fs::read(&processed_path)
            .ok()
            .and_then(|data| serde_json::from_slice::<HashSet<String>>(&data).ok())
            .unwrap_or_default();
        Self {
            host_id: Arc::new(
                std::env::var("ORION_NODE_AGENT_HOST_ID")
                    .unwrap_or_else(|_| "host_local".to_string()),
            ),
            storage_dir: Arc::new(storage_dir),
            libvirt_healthy: Arc::new(RwLock::new(false)),
            last_reconcile_at: Arc::new(RwLock::new(None)),
            processed_commands: Arc::new(Mutex::new(processed_commands)),
            desired_state: Arc::new(RwLock::new(DesiredState::default())),
            reconcile_status: Arc::new(RwLock::new(ReconcileStatus::new())),
            last_heartbeat_at: Arc::new(RwLock::new(None)),
            agent_ready: Arc::new(RwLock::new(false)),
        }
    }

    pub fn set_libvirt_healthy(&self, healthy: bool) {
        *self.libvirt_healthy.write() = healthy;
    }

    pub fn is_libvirt_healthy(&self) -> bool {
        *self.libvirt_healthy.read()
    }

    pub fn update_reconcile_time(&self) {
        *self.last_reconcile_at.write() = Some(chrono::Utc::now());
    }

    pub fn claim_command(&self, message_id: &str) -> anyhow::Result<bool> {
        if message_id.is_empty() {
            anyhow::bail!("command message_id is required")
        }

        let mut processed = self.processed_commands.lock();
        if processed.contains(message_id) {
            return Ok(false);
        }
        processed.insert(message_id.to_string());

        let path = self.storage_dir.join("processed_commands.json");
        let tmp_path = self.storage_dir.join("processed_commands.json.tmp");
        let data = serde_json::to_vec(&*processed)?;
        if let Err(err) = fs::write(&tmp_path, data).and_then(|_| fs::rename(&tmp_path, &path)) {
            processed.remove(message_id);
            return Err(err.into());
        }
        Ok(true)
    }

    pub fn update_desired_state(&self, desired: DesiredState) {
        *self.desired_state.write() = desired;
    }

    pub fn apply_desired_update(
        &self,
        instances: std::collections::HashMap<String, crate::domain::DesiredInstance>,
        deleted_instances: &[String],
        generation: i64,
    ) {
        let mut desired = self.desired_state.write();
        if generation < desired.generation {
            return;
        }
        for (id, instance) in instances {
            desired.instances.insert(id, instance);
        }
        for id in deleted_instances {
            desired.instances.remove(id);
        }
        desired.generation = generation;
    }

    pub fn get_desired_state(&self) -> DesiredState {
        self.desired_state.read().clone()
    }

    pub fn record_heartbeat(&self) {
        *self.last_heartbeat_at.write() = Some(Instant::now());
    }

    pub fn is_ready(&self) -> bool {
        if !self.is_libvirt_healthy() {
            return false;
        }
        self.last_reconcile_at
            .read()
            .map(|timestamp| {
                chrono::Utc::now().signed_duration_since(timestamp) < chrono::Duration::seconds(90)
            })
            .unwrap_or(false)
    }

    pub fn set_ready(&self, ready: bool) {
        *self.agent_ready.write() = ready;
    }

    pub fn record_reconcile_success(&self) {
        self.update_reconcile_time();
        self.reconcile_status.write().record_success();
    }

    pub fn record_reconcile_error(&self) {
        self.reconcile_status.write().record_error();
    }

    pub fn can_reconcile(&self) -> bool {
        let status = self.reconcile_status.read();
        status.can_reconcile() && status.is_circuit_breaker_ready()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::domain::{DesiredInstance, InstanceState};

    fn temp_dir(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-state-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        fs::create_dir_all(&dir).expect("create temp dir");
        dir
    }

    fn desired_instance(id: &str) -> DesiredInstance {
        DesiredInstance {
            instance_id: id.to_string(),
            name: format!("name-{id}"),
            vcpus: 1,
            memory_mb: 256,
            disk_gb: 4,
            image_id: "img".to_string(),
            image_source_path: String::new(),
            desired_state: InstanceState::Running,
            generation: 1,
        }
    }

    #[test]
    fn new_state_starts_unready_with_empty_desired_state() {
        let state = AgentState::new(temp_dir("fresh"));
        assert!(!state.is_libvirt_healthy());
        assert!(!state.is_ready());
        assert!(!*state.agent_ready.read());
        assert!(state.last_reconcile_at.read().is_none());
        assert!(state.last_heartbeat_at.read().is_none());
        assert_eq!(state.get_desired_state().generation, 0);
        assert!(state.get_desired_state().instances.is_empty());
        assert!(state.can_reconcile());
    }

    #[test]
    fn libvirt_health_flag_is_tracked() {
        let state = AgentState::new(temp_dir("health"));
        state.set_libvirt_healthy(true);
        assert!(state.is_libvirt_healthy());
        state.set_libvirt_healthy(false);
        assert!(!state.is_libvirt_healthy());
    }

    #[test]
    fn readiness_requires_healthy_libvirt_and_recent_reconcile() {
        let state = AgentState::new(temp_dir("ready"));
        state.update_reconcile_time();
        assert!(!state.is_ready(), "libvirt must be healthy");

        state.set_libvirt_healthy(true);
        assert!(state.is_ready(), "recent reconcile makes the agent ready");

        *state.last_reconcile_at.write() =
            Some(chrono::Utc::now() - chrono::Duration::seconds(120));
        assert!(!state.is_ready(), "stale reconcile expires readiness");
    }

    #[test]
    fn set_ready_flips_agent_ready_flag() {
        let state = AgentState::new(temp_dir("agent-ready"));
        state.set_ready(true);
        assert!(*state.agent_ready.read());
        state.set_ready(false);
        assert!(!*state.agent_ready.read());
    }

    #[test]
    fn record_heartbeat_updates_timestamp() {
        let state = AgentState::new(temp_dir("heartbeat"));
        assert!(state.last_heartbeat_at.read().is_none());
        state.record_heartbeat();
        assert!(state.last_heartbeat_at.read().is_some());
    }

    #[test]
    fn claim_command_requires_message_id() {
        let state = AgentState::new(temp_dir("claim-empty"));
        let error = state.claim_command("").expect_err("empty message id");
        assert!(error.to_string().contains("message_id"));
    }

    #[test]
    fn claim_command_is_idempotent() {
        let state = AgentState::new(temp_dir("claim"));
        assert!(state.claim_command("msg-1").expect("first claim"));
        assert!(!state.claim_command("msg-1").expect("duplicate claim"));
        assert!(state.claim_command("msg-2").expect("other claim"));
    }

    #[test]
    fn claim_command_persists_processed_ids() {
        let dir = temp_dir("claim-persist");
        {
            let state = AgentState::new(dir.clone());
            assert!(state.claim_command("msg-1").expect("first claim"));
        }

        let data = fs::read(dir.join("processed_commands.json")).expect("read processed commands");
        let stored: HashSet<String> = serde_json::from_slice(&data).expect("valid json");
        assert!(stored.contains("msg-1"));

        let restarted = AgentState::new(dir);
        assert!(!restarted
            .claim_command("msg-1")
            .expect("duplicate after restart"));
        assert!(restarted
            .claim_command("msg-2")
            .expect("new command after restart"));
    }

    #[test]
    fn claim_command_rolls_back_when_persistence_fails() {
        let missing_dir = std::env::temp_dir().join(format!(
            "orion-node-agent-state-missing-{}",
            uuid::Uuid::new_v4()
        ));
        let state = AgentState::new(missing_dir.clone());

        let error = state
            .claim_command("msg-1")
            .expect_err("persistence must fail");
        assert!(!error.to_string().is_empty());

        fs::create_dir_all(&missing_dir).expect("create storage dir");
        assert!(
            state.claim_command("msg-1").expect("claim after rollback"),
            "failed claim must not be recorded as processed"
        );
    }

    #[test]
    fn update_desired_state_replaces_state() {
        let state = AgentState::new(temp_dir("desired"));
        let mut instances = std::collections::HashMap::new();
        instances.insert("inst-1".to_string(), desired_instance("inst-1"));
        let desired = DesiredState {
            instances,
            generation: 7,
        };

        state.update_desired_state(desired);

        let current = state.get_desired_state();
        assert_eq!(current.generation, 7);
        assert_eq!(current.instances.len(), 1);
        assert_eq!(current.instances["inst-1"].vcpus, 1);
    }

    #[test]
    fn apply_desired_update_upserts_and_deletes_instances() {
        let state = AgentState::new(temp_dir("desired-update"));

        let mut instances = std::collections::HashMap::new();
        instances.insert("inst-1".to_string(), desired_instance("inst-1"));
        instances.insert("inst-2".to_string(), desired_instance("inst-2"));
        state.apply_desired_update(instances, &[], 4);

        let current = state.get_desired_state();
        assert_eq!(current.generation, 4);
        assert_eq!(current.instances.len(), 2);

        state.apply_desired_update(std::collections::HashMap::new(), &["inst-1".to_string()], 5);

        let current = state.get_desired_state();
        assert_eq!(current.generation, 5);
        assert!(!current.instances.contains_key("inst-1"));
        assert!(current.instances.contains_key("inst-2"));
    }

    #[test]
    fn apply_desired_update_ignores_stale_generation() {
        let state = AgentState::new(temp_dir("desired-stale"));
        let mut instances = std::collections::HashMap::new();
        instances.insert("inst-1".to_string(), desired_instance("inst-1"));
        state.apply_desired_update(instances, &[], 10);

        let mut stale = std::collections::HashMap::new();
        stale.insert("inst-2".to_string(), desired_instance("inst-2"));
        state.apply_desired_update(stale, &["inst-1".to_string()], 9);

        let current = state.get_desired_state();
        assert_eq!(current.generation, 10);
        assert!(current.instances.contains_key("inst-1"));
        assert!(!current.instances.contains_key("inst-2"));
    }

    #[test]
    fn reconcile_success_records_timestamp_and_resets_errors() {
        let state = AgentState::new(temp_dir("reconcile-success"));
        state.record_reconcile_error();
        state.record_reconcile_error();
        assert_eq!(state.reconcile_status.read().consecutive_errors, 2);

        state.record_reconcile_success();

        assert!(state.last_reconcile_at.read().is_some());
        assert!(state.reconcile_status.read().last_success_at.is_some());
        assert_eq!(state.reconcile_status.read().consecutive_errors, 0);
        assert!(state.can_reconcile());
    }

    #[test]
    fn reconcile_errors_open_circuit_breaker() {
        let state = AgentState::new(temp_dir("reconcile-errors"));
        for expected in 1..=4 {
            state.record_reconcile_error();
            assert_eq!(state.reconcile_status.read().consecutive_errors, expected);
            assert!(state.can_reconcile());
        }

        state.record_reconcile_error();
        assert!(state.reconcile_status.read().circuit_open);
        assert!(!state.can_reconcile());
    }
}
