use std::collections::HashMap;

use anyhow::{anyhow, Result};
use chrono::Utc;
use futures_util::StreamExt;
use serde::{Deserialize, Serialize};

use crate::domain::DesiredInstance;
use crate::state::AgentState;
use async_nats::jetstream::message::AckKind;

#[derive(Debug, Clone, Deserialize)]
pub struct ComputeCommand {
    pub message_id: String,
    pub operation_id: String,
    #[serde(default)]
    pub request_id: String,
    pub action: String,
    #[serde(rename = "payload")]
    pub payload: serde_json::Value,
}

#[derive(Debug, Clone, Deserialize)]
pub struct DesiredStateUpdate {
    #[serde(default)]
    pub host_id: String,
    #[serde(default)]
    pub instances: HashMap<String, DesiredInstance>,
    #[serde(default)]
    pub deleted_instances: Vec<String>,
    pub generation: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct BuildInstancePayload {
    pub instance_id: String,
    pub host_id: String,
    pub name: String,
    pub vcpus: u32,
    pub memory_mb: u64,
    pub disk_gb: u64,
    pub image: Option<ImagePayload>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ImagePayload {
    pub id: String,
    #[serde(default)]
    pub source_path: String,
    #[serde(default)]
    pub source_url: String,
    #[serde(default)]
    pub checksum_sha256: String,
    #[serde(default)]
    pub size_bytes: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct DestroyInstancePayload {
    pub instance_id: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct AttachVolumePayload {
    pub instance_id: String,
    pub volume_id: String,
    pub device_path: Option<String>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct DetachVolumePayload {
    pub instance_id: String,
    pub volume_id: String,
}

#[derive(Debug, Serialize)]
pub struct TaskEvent {
    pub event_type: String,
    pub operation_id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub observed_state: Option<String>,
    pub task: Task,
}

#[derive(Debug, Serialize)]
pub struct Task {
    pub id: String,
    pub kind: String,
    pub scope: String,
    pub target_ref: String,
    pub status: String,
    #[serde(rename = "requested_by")]
    pub requested_by: String,
    #[serde(rename = "request_id")]
    pub request_id: String,
    #[serde(rename = "cell_id")]
    pub cell_id: Option<String>,
    #[serde(rename = "host_id")]
    pub host_id: Option<String>,
    #[serde(rename = "error_code")]
    pub error_code: Option<String>,
    #[serde(rename = "error_message")]
    pub error_message: Option<String>,
    #[serde(rename = "created_at")]
    pub created_at: String,
    #[serde(rename = "updated_at")]
    pub updated_at: String,
}

pub struct NatsSubscriber {
    client: async_nats::Client,
    state: AgentState,
}

impl NatsSubscriber {
    pub async fn new(nats_url: &str, state: AgentState) -> Result<Self> {
        let client = async_nats::connect(nats_url).await?;
        Ok(Self { client, state })
    }

    pub async fn subscribe_to_compute_commands(&self) -> Result<()> {
        let jetstream = async_nats::jetstream::new(self.client.clone());

        tracing::info!("subscribing to compute commands via JetStream");

        let stream = jetstream
            .get_or_create_stream(async_nats::jetstream::stream::Config {
                name: "ORION_COMMANDS".to_string(),
                subjects: vec!["orion.command.compute.>".to_string()],
                ..Default::default()
            })
            .await?;

        jetstream
            .get_or_create_stream(async_nats::jetstream::stream::Config {
                name: "ORION_EVENTS".to_string(),
                subjects: vec!["orion.event.>".to_string()],
                ..Default::default()
            })
            .await?;

        let desired_stream = jetstream
            .get_or_create_stream(async_nats::jetstream::stream::Config {
                name: "ORION_DESIRED_STATE".to_string(),
                subjects: vec![
                    "orion.desired.compute.>".to_string(),
                    "orion.desired.volume.>".to_string(),
                ],
                ..Default::default()
            })
            .await?;

        let desired_state_sub = desired_stream
            .get_or_create_consumer(
                "node-agent-desired-state",
                async_nats::jetstream::consumer::pull::Config {
                    durable_name: Some("node-agent-desired-state".to_string()),
                    description: Some("Node agent desired state consumer".to_string()),
                    filter_subject: "orion.desired.compute.>".to_string(),
                    ack_policy: async_nats::jetstream::consumer::AckPolicy::Explicit,
                    ..Default::default()
                },
            )
            .await?;

        let desired_state_state = self.state.clone();
        tokio::spawn(async move {
            let mut messages = desired_state_sub.messages().await.unwrap();
            while let Some(msg) = messages.next().await {
                match msg {
                    Ok(msg) => {
                        let target_host = msg.message.subject.split('.').nth(3).unwrap_or_default();
                        if target_host != desired_state_state.host_id.as_str() && target_host != "*"
                        {
                            let _ = msg.ack().await;
                            continue;
                        }
                        if let Ok(state) =
                            serde_json::from_slice::<DesiredStateUpdate>(&msg.message.payload)
                        {
                            tracing::info!(
                                generation = state.generation,
                                instances = state.instances.len(),
                                "received desired state update"
                            );
                            desired_state_state.apply_desired_update(
                                state.instances,
                                &state.deleted_instances,
                                state.generation,
                            );
                            desired_state_state.set_ready(true);
                        }
                        let _ = msg.ack().await;
                    }
                    Err(e) => tracing::error!(error = %e, "desired state message error"),
                }
            }
        });

        loop {
            match self.subscribe_once(&stream).await {
                Ok(()) => tracing::info!("subscription ended, reconnecting..."),
                Err(e) => {
                    tracing::error!(error = %e, "subscription error, reconnecting...");
                    tokio::time::sleep(tokio::time::Duration::from_secs(1)).await;
                }
            }
        }
    }

    async fn subscribe_once(&self, stream: &async_nats::jetstream::stream::Stream) -> Result<()> {
        let consumer = stream
            .get_or_create_consumer(
                "node-agent-commands",
                async_nats::jetstream::consumer::pull::Config {
                    durable_name: Some("node-agent-commands".to_string()),
                    description: Some("Node agent command consumer".to_string()),
                    filter_subject: "orion.command.compute.>".to_string(),
                    ack_policy: async_nats::jetstream::consumer::AckPolicy::Explicit,
                    ..Default::default()
                },
            )
            .await?;

        let mut messages = consumer.messages().await?;

        while let Some(message) = messages.next().await {
            match message {
                Ok(msg) => {
                    let subject = msg.subject.to_string();
                    tracing::debug!(subject = %subject, "received compute command");

                    let payload = msg.message.payload.clone();
                    let cmd: ComputeCommand = match serde_json::from_slice(&payload) {
                        Ok(c) => c,
                        Err(e) => {
                            tracing::error!(error = %e, "failed to parse compute command");
                            let (_, acker) = msg.split();
                            let _ = acker.ack_with(AckKind::Nak(None)).await;
                            continue;
                        }
                    };

                    let operation_id = cmd.operation_id.clone();
                    let action = cmd.action.clone();
                    if !self.state.claim_command(&cmd.message_id)? {
                        let (_, acker) = msg.split();
                        acker.ack().await.map_err(|err| anyhow!(err.to_string()))?;
                        continue;
                    }

                    match self.handle_message_payload(&cmd).await {
                        Ok(observed_state) => {
                            self.publish_task_event(
                                &operation_id,
                                &cmd.request_id,
                                &action,
                                "succeeded",
                                None,
                                None,
                                observed_state.as_deref(),
                            )
                            .await?;
                            let (_, acker) = msg.split();
                            if let Err(e) = acker.ack().await {
                                tracing::error!(error = %e, "failed to ack message");
                            }
                        }
                        Err(e) => {
                            tracing::error!(error = %e, "failed to handle compute command");
                            self.publish_task_event(
                                &operation_id,
                                &cmd.request_id,
                                &action,
                                "failed",
                                Some("EXECUTION_FAILED"),
                                Some(e.to_string()),
                                None,
                            )
                            .await?;
                            let (_, acker) = msg.split();
                            if let Err(e) = acker.ack_with(AckKind::Nak(None)).await {
                                tracing::error!(error = %e, "failed to nak message");
                            }
                        }
                    }
                }
                Err(e) => {
                    tracing::error!(error = %e, "message error");
                }
            }
        }

        Ok(())
    }

    async fn handle_message_payload(&self, cmd: &ComputeCommand) -> Result<Option<String>> {
        execute_command(&self.state, cmd).await
    }

    async fn publish_task_event(
        &self,
        operation_id: &str,
        request_id: &str,
        action: &str,
        status: &str,
        error_code: Option<&str>,
        error_message: Option<String>,
        observed_state: Option<&str>,
    ) -> Result<()> {
        let event = build_task_event(
            operation_id,
            request_id,
            action,
            status,
            error_code,
            error_message,
            observed_state,
        );

        let payload = serde_json::to_vec(&event)?;

        let jetstream = async_nats::jetstream::new(self.client.clone());
        let ack = jetstream
            .publish(event_subject(status), payload.into())
            .await?;
        ack.await?;

        tracing::info!(
            operation_id = %operation_id,
            status = %status,
            "published task event"
        );

        Ok(())
    }
}

fn event_subject(status: &str) -> &'static str {
    if status == "failed" {
        "orion.event.compute.instance.failed.v1"
    } else {
        "orion.event.compute.instance.created.v1"
    }
}

fn build_task_event(
    operation_id: &str,
    request_id: &str,
    action: &str,
    status: &str,
    error_code: Option<&str>,
    error_message: Option<String>,
    observed_state: Option<&str>,
) -> TaskEvent {
    let now = Utc::now().to_rfc3339();

    let task = Task {
        id: format!("tsk_{}", &operation_id[..8.min(operation_id.len())]),
        kind: format!("server.{}", action.replace("_", ".")),
        scope: "project".to_string(),
        target_ref: operation_id.to_string(),
        status: status.to_string(),
        requested_by: "node-agent".to_string(),
        request_id: if request_id.is_empty() {
            operation_id.to_string()
        } else {
            request_id.to_string()
        },
        cell_id: None,
        host_id: None,
        error_code: error_code.map(String::from),
        error_message,
        created_at: now.clone(),
        updated_at: now,
    };

    TaskEvent {
        event_type: format!("task.{}", status),
        operation_id: operation_id.to_string(),
        observed_state: observed_state.map(String::from),
        task,
    }
}

fn build_request_from_payload(req: BuildInstancePayload) -> crate::http_types::BuildServerRequest {
    let image = req.image.unwrap_or(ImagePayload {
        id: String::new(),
        source_path: String::new(),
        source_url: String::new(),
        checksum_sha256: String::new(),
        size_bytes: 0,
    });

    crate::http_types::BuildServerRequest {
        server_id: req.instance_id,
        host_id: req.host_id,
        name: req.name,
        image: crate::http_types::ImageSource {
            id: image.id,
            source_path: image.source_path,
            source_url: image.source_url,
            checksum_sha256: image.checksum_sha256,
            size_bytes: image.size_bytes,
        },
        ports: vec![],
        vcpus: req.vcpus,
        memory_mb: req.memory_mb as u32,
        disk_gb: req.disk_gb as u32,
    }
}

async fn execute_command(state: &AgentState, cmd: &ComputeCommand) -> Result<Option<String>> {
    tracing::info!(
        action = %cmd.action,
        message_id = %cmd.message_id,
        operation_id = %cmd.operation_id,
        "processing compute command"
    );

    match cmd.action.as_str() {
        "build_instance" => handle_build_instance(state, cmd.payload.clone())
            .await
            .map(Some),
        "destroy_instance" => handle_destroy_instance(state, cmd.payload.clone())
            .await
            .map(|_| None),
        "attach_volume" => handle_attach_volume(cmd.payload.clone())
            .await
            .map(|_| None),
        "detach_volume" => handle_detach_volume(cmd.payload.clone())
            .await
            .map(|_| None),
        "observe_instance" => handle_observe_instance(cmd.payload.clone())
            .await
            .map(|_| None),
        _ => {
            tracing::warn!(action = %cmd.action, "unknown compute command action");
            Ok(None)
        }
    }
}

async fn handle_build_instance(state: &AgentState, payload: serde_json::Value) -> Result<String> {
    let req: BuildInstancePayload = serde_json::from_value(payload)?;
    tracing::info!(
        instance_id = %req.instance_id,
        host_id = %req.host_id,
        name = %req.name,
        "handle_build_instance"
    );

    let http_req = build_request_from_payload(req);
    let storage_dir = state.storage_dir.clone();

    let result =
        tokio::task::spawn_blocking(move || crate::sync::build_server_sync(&storage_dir, http_req))
            .await??;

    Ok(result.status)
}

async fn handle_destroy_instance(state: &AgentState, payload: serde_json::Value) -> Result<()> {
    let req: DestroyInstancePayload = serde_json::from_value(payload)?;
    tracing::info!(instance_id = %req.instance_id, "handle_destroy_instance");

    let storage_dir = state.storage_dir.clone();

    tokio::task::spawn_blocking(move || {
        crate::sync::delete_server_sync(&storage_dir, &req.instance_id)
    })
    .await??;

    Ok(())
}

async fn handle_attach_volume(payload: serde_json::Value) -> Result<()> {
    let req: AttachVolumePayload = serde_json::from_value(payload)?;
    tracing::info!(
        instance_id = %req.instance_id,
        volume_id = %req.volume_id,
        "handle_attach_volume"
    );

    let vol_req = crate::http_types::AttachVolumeRequest {
        volume_id: req.volume_id.clone(),
        device_path: req.device_path.unwrap_or_default(),
    };

    let instance_id = req.instance_id.clone();

    tokio::task::spawn_blocking(move || crate::sync::attach_volume_sync(&instance_id, vol_req))
        .await??;

    Ok(())
}

async fn handle_detach_volume(payload: serde_json::Value) -> Result<()> {
    let req: DetachVolumePayload = serde_json::from_value(payload)?;
    tracing::info!(
        instance_id = %req.instance_id,
        volume_id = %req.volume_id,
        "handle_detach_volume"
    );

    let vol_req = crate::http_types::DetachVolumeRequest {
        volume_id: req.volume_id.clone(),
        device_path: String::new(),
    };

    tokio::task::spawn_blocking(move || crate::sync::detach_volume_sync(&req.instance_id, vol_req))
        .await??;

    Ok(())
}

async fn handle_observe_instance(payload: serde_json::Value) -> Result<()> {
    let req: DestroyInstancePayload = serde_json::from_value(payload)?;
    tracing::info!(instance_id = %req.instance_id, "handle_observe_instance");

    tokio::task::spawn_blocking(move || crate::sync::get_server_sync(&req.instance_id)).await??;

    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_state(tag: &str) -> AgentState {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-nats-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        std::fs::create_dir_all(&dir).expect("create temp dir");
        AgentState::new(dir)
    }

    fn unique_id(tag: &str) -> String {
        format!("{tag}-{}", uuid::Uuid::new_v4())
    }

    #[test]
    fn compute_command_deserializes_optional_request_id() {
        let with_request: ComputeCommand = serde_json::from_str(
            r#"{"message_id":"m1","operation_id":"op1","request_id":"req1","action":"build_instance","payload":{"instance_id":"i1"}}"#,
        )
        .expect("deserialize command");
        assert_eq!(with_request.message_id, "m1");
        assert_eq!(with_request.operation_id, "op1");
        assert_eq!(with_request.request_id, "req1");
        assert_eq!(with_request.action, "build_instance");
        assert_eq!(with_request.payload["instance_id"], "i1");

        let without_request: ComputeCommand = serde_json::from_str(
            r#"{"message_id":"m2","operation_id":"op2","action":"destroy_instance","payload":{}}"#,
        )
        .expect("deserialize command without request id");
        assert!(without_request.request_id.is_empty());
        assert_eq!(without_request.payload, serde_json::json!({}));
    }

    #[test]
    fn compute_command_requires_identity_fields() {
        assert!(serde_json::from_str::<ComputeCommand>(r#"{"action":"build_instance"}"#).is_err());
        assert!(serde_json::from_str::<ComputeCommand>(r#"{"message_id":"m"}"#).is_err());
    }

    #[test]
    fn desired_state_update_defaults_missing_collections() {
        let update: DesiredStateUpdate =
            serde_json::from_str(r#"{"generation":12}"#).expect("deserialize update");
        assert_eq!(update.generation, 12);
        assert!(update.host_id.is_empty());
        assert!(update.instances.is_empty());
        assert!(update.deleted_instances.is_empty());

        let full: DesiredStateUpdate = serde_json::from_str(
            r#"{"host_id":"host-a","generation":3,"deleted_instances":["old"],"instances":{"inst":{"instance_id":"inst","name":"n","vcpus":2,"memory_mb":1024,"disk_gb":10,"image_id":"img","desired_state":"Running","generation":3}}}"#,
        )
        .expect("deserialize full update");
        assert_eq!(full.host_id, "host-a");
        assert_eq!(full.deleted_instances, vec!["old".to_string()]);
        assert_eq!(full.instances["inst"].vcpus, 2);
        assert_eq!(
            full.instances["inst"].desired_state,
            crate::domain::InstanceState::Running
        );
    }

    #[test]
    fn build_instance_payload_defaults_image_fields() {
        let payload: BuildInstancePayload = serde_json::from_str(
            r#"{"instance_id":"i1","host_id":"h1","name":"web","vcpus":4,"memory_mb":2048,"disk_gb":20,"image":{"id":"img-1"}}"#,
        )
        .expect("deserialize payload");
        let image = payload.image.expect("image payload");
        assert_eq!(image.id, "img-1");
        assert!(image.source_path.is_empty());
        assert!(image.source_url.is_empty());
        assert!(image.checksum_sha256.is_empty());
        assert_eq!(image.size_bytes, 0);

        let without_image: BuildInstancePayload = serde_json::from_str(
            r#"{"instance_id":"i1","host_id":"h1","name":"web","vcpus":1,"memory_mb":512,"disk_gb":5}"#,
        )
        .expect("deserialize payload without image");
        assert!(without_image.image.is_none());
    }

    #[test]
    fn volume_and_destroy_payloads_deserialize() {
        let attach: AttachVolumePayload = serde_json::from_str(
            r#"{"instance_id":"i1","volume_id":"v1","device_path":"/dev/orion-vol-1"}"#,
        )
        .expect("deserialize attach payload");
        assert_eq!(attach.device_path.as_deref(), Some("/dev/orion-vol-1"));

        let attach_without_path: AttachVolumePayload =
            serde_json::from_str(r#"{"instance_id":"i1","volume_id":"v1"}"#)
                .expect("deserialize attach payload without path");
        assert!(attach_without_path.device_path.is_none());

        let detach: DetachVolumePayload =
            serde_json::from_str(r#"{"instance_id":"i1","volume_id":"v1"}"#)
                .expect("deserialize detach payload");
        assert_eq!(detach.volume_id, "v1");

        let destroy: DestroyInstancePayload =
            serde_json::from_str(r#"{"instance_id":"i1","extra":"ignored"}"#)
                .expect("deserialize destroy payload");
        assert_eq!(destroy.instance_id, "i1");
    }

    #[test]
    fn build_request_from_payload_maps_image_and_sizes() {
        let request = build_request_from_payload(BuildInstancePayload {
            instance_id: "inst-1".to_string(),
            host_id: "host-1".to_string(),
            name: "web".to_string(),
            vcpus: 4,
            memory_mb: 4096,
            disk_gb: 40,
            image: Some(ImagePayload {
                id: "img-1".to_string(),
                source_path: "/images/base.qcow2".to_string(),
                source_url: "https://example.invalid/base.qcow2".to_string(),
                checksum_sha256: "abc".to_string(),
                size_bytes: 1024,
            }),
        });

        assert_eq!(request.server_id, "inst-1");
        assert_eq!(request.host_id, "host-1");
        assert_eq!(request.name, "web");
        assert_eq!(request.vcpus, 4);
        assert_eq!(request.memory_mb, 4096);
        assert_eq!(request.disk_gb, 40);
        assert!(request.ports.is_empty());
        assert_eq!(request.image.id, "img-1");
        assert_eq!(request.image.source_path, "/images/base.qcow2");
        assert_eq!(
            request.image.source_url,
            "https://example.invalid/base.qcow2"
        );
        assert_eq!(request.image.checksum_sha256, "abc");
        assert_eq!(request.image.size_bytes, 1024);
    }

    #[test]
    fn build_request_from_payload_defaults_missing_image() {
        let request = build_request_from_payload(BuildInstancePayload {
            instance_id: "inst-2".to_string(),
            host_id: String::new(),
            name: "db".to_string(),
            vcpus: 1,
            memory_mb: 512,
            disk_gb: 5,
            image: None,
        });

        assert!(request.image.id.is_empty());
        assert!(request.image.source_path.is_empty());
        assert!(request.image.source_url.is_empty());
        assert!(request.image.checksum_sha256.is_empty());
        assert_eq!(request.image.size_bytes, 0);
    }

    #[test]
    fn event_subject_switches_on_status() {
        assert_eq!(
            event_subject("failed"),
            "orion.event.compute.instance.failed.v1"
        );
        assert_eq!(
            event_subject("succeeded"),
            "orion.event.compute.instance.created.v1"
        );
    }

    #[test]
    fn task_event_for_success_carries_task_metadata() {
        let event = build_task_event(
            "op-1234567890",
            "",
            "build_instance",
            "succeeded",
            None,
            None,
            Some("active"),
        );

        assert_eq!(event.event_type, "task.succeeded");
        assert_eq!(event.operation_id, "op-1234567890");
        assert_eq!(event.observed_state.as_deref(), Some("active"));
        assert_eq!(event.task.id, "tsk_op-12345");
        assert_eq!(event.task.kind, "server.build.instance");
        assert_eq!(event.task.scope, "project");
        assert_eq!(event.task.target_ref, "op-1234567890");
        assert_eq!(event.task.status, "succeeded");
        assert_eq!(event.task.requested_by, "node-agent");
        assert_eq!(event.task.request_id, "op-1234567890");
        assert!(event.task.cell_id.is_none());
        assert!(event.task.host_id.is_none());
        assert!(event.task.error_code.is_none());
        assert!(event.task.error_message.is_none());
        assert_eq!(event.task.created_at, event.task.updated_at);

        let json = serde_json::to_value(&event).expect("serialize event");
        assert_eq!(json["task"]["request_id"], "op-1234567890");
        assert_eq!(json["observed_state"], "active");
        assert!(json["task"]["error_code"].is_null());
    }

    #[test]
    fn task_event_uses_request_id_when_present() {
        let event = build_task_event(
            "op-1",
            "req-9",
            "destroy_instance",
            "succeeded",
            None,
            None,
            None,
        );
        assert_eq!(event.task.request_id, "req-9");
        assert_eq!(event.task.id, "tsk_op-1");
        assert_eq!(event.task.kind, "server.destroy.instance");
        assert!(event.observed_state.is_none());
    }

    #[test]
    fn task_event_for_failure_reports_error_details() {
        let event = build_task_event(
            "op-2",
            "req-2",
            "attach_volume",
            "failed",
            Some("EXECUTION_FAILED"),
            Some("boom".to_string()),
            None,
        );

        assert_eq!(event.event_type, "task.failed");
        assert_eq!(event.task.error_code.as_deref(), Some("EXECUTION_FAILED"));
        assert_eq!(event.task.error_message.as_deref(), Some("boom"));
        assert_eq!(event.task.status, "failed");

        let json = serde_json::to_value(&event).expect("serialize event");
        assert_eq!(json["task"]["error_code"], "EXECUTION_FAILED");
        assert_eq!(json["task"]["error_message"], "boom");
        assert!(json.get("observed_state").is_none());
    }

    #[tokio::test]
    async fn execute_command_rejects_unknown_action() {
        let state = temp_state("unknown-action");
        let command = ComputeCommand {
            message_id: "m1".to_string(),
            operation_id: "op1".to_string(),
            request_id: String::new(),
            action: "migrate_instance".to_string(),
            payload: serde_json::json!({}),
        };

        assert!(execute_command(&state, &command)
            .await
            .expect("unknown action is ignored")
            .is_none());
    }

    #[tokio::test]
    async fn execute_command_propagates_invalid_payload() {
        let state = temp_state("invalid-payload");
        let command = ComputeCommand {
            message_id: "m1".to_string(),
            operation_id: "op1".to_string(),
            request_id: String::new(),
            action: "build_instance".to_string(),
            payload: serde_json::json!({"instance_id": "i1"}),
        };

        let error = execute_command(&state, &command)
            .await
            .expect_err("missing build fields must fail");
        assert!(!error.to_string().is_empty());
    }

    #[tokio::test]
    async fn handle_build_instance_requires_resolvable_image() {
        let state = temp_state("build-missing-image");
        let instance_id = unique_id("build");
        let payload = serde_json::json!({
            "instance_id": instance_id,
            "host_id": "host-1",
            "name": "web",
            "vcpus": 1,
            "memory_mb": 512,
            "disk_gb": 1,
            "image": { "id": "img-missing" }
        });

        let error = handle_build_instance(&state, payload)
            .await
            .expect_err("image is not resolvable");
        let message = error.to_string();
        assert!(
            message.contains("libvirt") || message.contains("img-missing"),
            "unexpected error: {message}"
        );
    }

    #[tokio::test]
    async fn handle_destroy_instance_removes_instance_files_or_reports_libvirt() {
        let state = temp_state("destroy");
        let instance_id = unique_id("destroy");
        let disk = state.storage_dir.join(format!("{instance_id}.qcow2"));
        let xml = state.storage_dir.join(format!("{instance_id}.xml"));
        std::fs::write(&disk, b"disk").expect("write disk");
        std::fs::write(&xml, b"xml").expect("write xml");

        let payload = serde_json::json!({"instance_id": instance_id});
        match handle_destroy_instance(&state, payload).await {
            Ok(()) => {
                assert!(!disk.exists(), "destroy must remove the overlay disk");
                assert!(!xml.exists(), "destroy must remove the domain xml");
            }
            Err(error) => assert!(
                error.to_string().contains("libvirt"),
                "unexpected error: {error}"
            ),
        }
    }

    #[tokio::test]
    async fn handle_attach_volume_reports_missing_domain() {
        let payload = serde_json::json!({
            "instance_id": unique_id("attach"),
            "volume_id": "vol-1",
            "device_path": "/dev/orion-vol-1"
        });

        assert!(handle_attach_volume(payload).await.is_err());
    }

    #[tokio::test]
    async fn handle_detach_volume_reports_missing_domain() {
        let payload = serde_json::json!({
            "instance_id": unique_id("detach"),
            "volume_id": "vol-1"
        });

        assert!(handle_detach_volume(payload).await.is_err());
    }

    #[tokio::test]
    async fn handle_observe_instance_reports_missing_domain() {
        let payload = serde_json::json!({"instance_id": unique_id("observe")});

        assert!(handle_observe_instance(payload).await.is_err());
    }
}
