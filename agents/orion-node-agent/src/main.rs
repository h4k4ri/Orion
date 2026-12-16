use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use anyhow::{Context, Result};
use axum::{extract::State, routing::get, Router};
use tonic::Request;
use tower_http::trace::TraceLayer;
use tracing::info;
use uuid::Uuid;

mod common;
mod domain;
mod generated;
mod grpc;
mod http_types;
mod nats;
mod reconcile;
mod state;
mod sync;

use crate::grpc::NodeAgentGrpcService;
use crate::reconcile::Reconciler;
use crate::state::AgentState;

const DEFAULT_STORAGE_DIR: &str = "/var/tmp/orion-node-agent";
const DEFAULT_GRPC_PORT: u16 = 50051;
const DEFAULT_NATS_URL: &str = "nats://localhost:4222";
const DEFAULT_PLACEMENT_ADDR: &str = "127.0.0.1:50053";
const DEFAULT_HTTP_PORT: &str = "8084";

struct AgentEnvConfig {
    storage_dir: PathBuf,
    grpc_port: u16,
    nats_url: String,
}

fn agent_env_config(get: impl Fn(&str) -> Option<String>) -> AgentEnvConfig {
    let storage_dir = get("ORION_NODE_AGENT_STORAGE_DIR")
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(DEFAULT_STORAGE_DIR));
    let grpc_port = get("ORION_NODE_AGENT_GRPC_PORT")
        .and_then(|value| value.parse().ok())
        .unwrap_or(DEFAULT_GRPC_PORT);
    let nats_url = get("ORION_NATS_URL").unwrap_or_else(|| DEFAULT_NATS_URL.to_string());
    AgentEnvConfig {
        storage_dir,
        grpc_port,
        nats_url,
    }
}

struct HeartbeatHostSettings {
    host_id: String,
    cell_id: String,
    node_agent_url: String,
    volume_agent_url: String,
    network_agent_url: String,
    availability_zone: String,
    host_aggregate: String,
}

fn heartbeat_host_settings(get: impl Fn(&str) -> Option<String>) -> HeartbeatHostSettings {
    HeartbeatHostSettings {
        host_id: get("ORION_NODE_AGENT_HOST_ID").unwrap_or_else(|| "host_local".to_string()),
        cell_id: get("ORION_NODE_AGENT_CELL_ID").unwrap_or_else(|| "cell_local".to_string()),
        node_agent_url: get("ORION_NODE_AGENT_GRPC_ADDR")
            .unwrap_or_else(|| "127.0.0.1:50051".to_string()),
        volume_agent_url: get("ORION_VOLUME_HOST_AGENT_GRPC_ADDR")
            .unwrap_or_else(|| "127.0.0.1:50055".to_string()),
        network_agent_url: get("ORION_NETWORK_HOST_AGENT_GRPC_ADDR")
            .unwrap_or_else(|| "127.0.0.1:50054".to_string()),
        availability_zone: get("ORION_NODE_AGENT_AVAILABILITY_ZONE").unwrap_or_default(),
        host_aggregate: get("ORION_NODE_AGENT_HOST_AGGREGATE").unwrap_or_default(),
    }
}

#[tokio::main]
async fn main() -> Result<()> {
    orion_host_kit::init_logging("orion-node-agent");

    let config = agent_env_config(|key| std::env::var(key).ok());
    std::fs::create_dir_all(&config.storage_dir)
        .with_context(|| format!("failed to create {}", config.storage_dir.display()))?;

    let agent_state = AgentState::new(config.storage_dir.clone());

    let grpc_addr: SocketAddr = format!("0.0.0.0:{}", config.grpc_port).parse().unwrap();

    info!(
        grpc_addr = %grpc_addr,
        nats_url = %config.nats_url,
        "orion-node-agent starting"
    );

    let nats_subscriber = nats::NatsSubscriber::new(&config.nats_url, agent_state.clone()).await?;

    spawn_placement_heartbeat();

    let grpc_service = NodeAgentGrpcService::new(agent_state.clone());
    let metrics = grpc_service.metrics();
    let svc = grpc_service.into_service();
    let mut server_builder = tonic::transport::Server::builder().layer(TraceLayer::new_for_grpc());
    if let Some(tls) = orion_host_kit::tls::server_tls_config_from_env()? {
        server_builder = server_builder.tls_config(tls)?;
    }
    let server = server_builder
        .add_service(svc)
        .serve_with_shutdown(grpc_addr, async {
            let _ = tokio::signal::ctrl_c().await;
            tracing::info!("node agent shutdown requested");
        });

    let http_state = agent_state.clone();
    tokio::spawn(async move {
        if let Err(e) = nats_subscriber.subscribe_to_compute_commands().await {
            tracing::error!(error = %e, "NATS subscriber error");
        }
    });

    let reconciler = Reconciler::new(agent_state.clone());
    tokio::spawn(async move {
        reconciler.run().await;
    });

    let metrics_addr: SocketAddr = format!(
        "0.0.0.0:{}",
        std::env::var("ORION_NODE_AGENT_HTTP_PORT")
            .unwrap_or_else(|_| DEFAULT_HTTP_PORT.to_string())
    )
    .parse()
    .context("invalid node agent HTTP port")?;
    tokio::spawn(serve_http(metrics_addr, http_state, metrics));

    info!("gRPC server listening on {}", grpc_addr);
    server.await.context("gRPC server error")?;

    Ok(())
}

fn spawn_placement_heartbeat() {
    let placement_addr = std::env::var("ORION_PLACEMENT_GRPC_ADDR")
        .unwrap_or_else(|_| DEFAULT_PLACEMENT_ADDR.to_string());
    let endpoint = format!("http://{placement_addr}");

    tokio::spawn(async move {
        loop {
            match crate::generated::placement::placement_service_client::PlacementServiceClient::connect(endpoint.clone()).await {
                Ok(mut client) => {
                    let settings = heartbeat_host_settings(|key| std::env::var(key).ok());
                    let host_id = settings.host_id.clone();
                    let request = crate::generated::placement::RegisterHostRequest {
                        host_id: settings.host_id,
                        cell_id: settings.cell_id,
                        node_agent_url: settings.node_agent_url,
                        volume_host_agent_url: settings.volume_agent_url,
                        network_host_agent_url: settings.network_agent_url,
                        vcpus_total: 64,
                        memory_mb_total: 262144,
                        disk_gb_total: 4096,
                        traits: vec!["KVM".to_string(), "qemu".to_string()],
                        availability_zone: settings.availability_zone,
                        host_aggregate: settings.host_aggregate,
                    };
                    let mut request = Request::new(crate::generated::placement::HeartbeatRequest {
                        host: Some(request),
                    });
                    if let Ok(value) = format!("node-heartbeat-{}", Uuid::new_v4()).parse() {
                        request.metadata_mut().insert("x-request-id", value);
                    }
                    match client.heartbeat(request).await {
                        Ok(response) => {
                            if response.into_inner().accepted {
                                tracing::debug!(host_id = %host_id, "placement heartbeat accepted");
                            } else {
                                tracing::warn!(host_id = %host_id, "placement heartbeat rejected");
                            }
                        }
                        Err(error) => tracing::warn!(error = %error, "placement heartbeat failed"),
                    }
                }
                Err(error) => tracing::warn!(error = %error, "placement connection failed"),
            }
            tokio::time::sleep(Duration::from_secs(15)).await;
        }
    });
}

fn readiness(state: &AgentState) -> (axum::http::StatusCode, &'static str) {
    let libvirt_ok = state.is_libvirt_healthy();
    let agent_ready = state.is_ready();
    let status = if libvirt_ok && agent_ready {
        "ready"
    } else if !libvirt_ok {
        "libvirt_down"
    } else {
        "initializing"
    };
    let code = if agent_ready && libvirt_ok {
        axum::http::StatusCode::OK
    } else {
        axum::http::StatusCode::SERVICE_UNAVAILABLE
    };
    (code, status)
}

fn http_router(state: AgentState, metrics: Arc<grpc::GrpcMetrics>) -> Router {
    Router::new()
        .route("/healthz", get(|| async { "ok" }))
        .route(
            "/readyz",
            get(move || async move {
                let (code, status) = readiness(&state);
                (code, status)
            }),
        )
        .route(
            "/metrics",
            get(
                |State(metrics): State<Arc<grpc::GrpcMetrics>>| async move { metrics.prometheus() },
            ),
        )
        .with_state(metrics)
}

async fn serve_http(addr: SocketAddr, state: AgentState, metrics: Arc<grpc::GrpcMetrics>) {
    let app = http_router(state, metrics);
    let listener = match tokio::net::TcpListener::bind(addr).await {
        Ok(listener) => listener,
        Err(err) => {
            tracing::error!(error = %err, "node agent HTTP server bind failed");
            return;
        }
    };
    if let Err(err) = axum::serve(listener, app).await {
        tracing::error!(error = %err, "node agent HTTP server failed");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_state(tag: &str) -> AgentState {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-main-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        std::fs::create_dir_all(&dir).expect("create temp dir");
        AgentState::new(dir)
    }

    fn free_port() -> u16 {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind ephemeral port");
        let port = listener.local_addr().expect("local addr").port();
        drop(listener);
        port
    }

    fn env_from(pairs: &'static [(&'static str, &'static str)]) -> impl Fn(&str) -> Option<String> {
        move |key| {
            pairs
                .iter()
                .find(|(name, _)| *name == key)
                .map(|(_, value)| (*value).to_string())
        }
    }

    #[test]
    fn agent_env_config_uses_defaults() {
        let config = agent_env_config(|_| None);
        assert_eq!(config.storage_dir, PathBuf::from(DEFAULT_STORAGE_DIR));
        assert_eq!(config.grpc_port, DEFAULT_GRPC_PORT);
        assert_eq!(config.nats_url, DEFAULT_NATS_URL);
    }

    #[test]
    fn agent_env_config_reads_overrides() {
        let config = agent_env_config(env_from(&[
            ("ORION_NODE_AGENT_STORAGE_DIR", "/srv/orion"),
            ("ORION_NODE_AGENT_GRPC_PORT", "60000"),
            ("ORION_NATS_URL", "nats://nats.internal:4222"),
        ]));
        assert_eq!(config.storage_dir, PathBuf::from("/srv/orion"));
        assert_eq!(config.grpc_port, 60000);
        assert_eq!(config.nats_url, "nats://nats.internal:4222");
    }

    #[test]
    fn agent_env_config_falls_back_on_invalid_port() {
        let config = agent_env_config(env_from(&[("ORION_NODE_AGENT_GRPC_PORT", "not-a-port")]));
        assert_eq!(config.grpc_port, DEFAULT_GRPC_PORT);
    }

    #[test]
    fn heartbeat_host_settings_use_defaults() {
        let settings = heartbeat_host_settings(|_| None);
        assert_eq!(settings.host_id, "host_local");
        assert_eq!(settings.cell_id, "cell_local");
        assert_eq!(settings.node_agent_url, "127.0.0.1:50051");
        assert_eq!(settings.volume_agent_url, "127.0.0.1:50055");
        assert_eq!(settings.network_agent_url, "127.0.0.1:50054");
        assert!(settings.availability_zone.is_empty());
        assert!(settings.host_aggregate.is_empty());
    }

    #[test]
    fn heartbeat_host_settings_read_overrides() {
        let settings = heartbeat_host_settings(env_from(&[
            ("ORION_NODE_AGENT_HOST_ID", "host-42"),
            ("ORION_NODE_AGENT_CELL_ID", "cell-7"),
            ("ORION_NODE_AGENT_GRPC_ADDR", "10.0.0.1:50051"),
            ("ORION_VOLUME_HOST_AGENT_GRPC_ADDR", "10.0.0.2:50055"),
            ("ORION_NETWORK_HOST_AGENT_GRPC_ADDR", "10.0.0.3:50054"),
            ("ORION_NODE_AGENT_AVAILABILITY_ZONE", "az-a"),
            ("ORION_NODE_AGENT_HOST_AGGREGATE", "agg-1"),
        ]));
        assert_eq!(settings.host_id, "host-42");
        assert_eq!(settings.cell_id, "cell-7");
        assert_eq!(settings.node_agent_url, "10.0.0.1:50051");
        assert_eq!(settings.volume_agent_url, "10.0.0.2:50055");
        assert_eq!(settings.network_agent_url, "10.0.0.3:50054");
        assert_eq!(settings.availability_zone, "az-a");
        assert_eq!(settings.host_aggregate, "agg-1");
    }

    #[test]
    fn readiness_reports_libvirt_down() {
        let state = temp_state("readiness-libvirt");
        let (code, status) = readiness(&state);
        assert_eq!(code, axum::http::StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(status, "libvirt_down");
    }

    #[test]
    fn readiness_reports_initializing_before_first_reconcile() {
        let state = temp_state("readiness-initializing");
        state.set_libvirt_healthy(true);

        let (code, status) = readiness(&state);
        assert_eq!(code, axum::http::StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(status, "initializing");

        *state.last_reconcile_at.write() =
            Some(chrono::Utc::now() - chrono::Duration::seconds(120));
        let (code, status) = readiness(&state);
        assert_eq!(code, axum::http::StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(status, "initializing");
    }

    #[test]
    fn readiness_reports_ready_after_reconcile() {
        let state = temp_state("readiness-ready");
        state.set_libvirt_healthy(true);
        state.update_reconcile_time();

        let (code, status) = readiness(&state);
        assert_eq!(code, axum::http::StatusCode::OK);
        assert_eq!(status, "ready");
    }

    async fn get(url: &str) -> reqwest::Response {
        reqwest::get(url).await.expect("http request")
    }

    async fn wait_until_serving(addr: SocketAddr) {
        let deadline = tokio::time::Instant::now() + Duration::from_secs(5);
        loop {
            match reqwest::get(format!("http://{addr}/healthz")).await {
                Ok(response) if response.status().is_success() => return,
                _ => {}
            }
            assert!(
                tokio::time::Instant::now() < deadline,
                "http server did not start in time"
            );
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    }

    #[tokio::test]
    async fn serve_http_exposes_health_ready_and_metrics() {
        let state = temp_state("serve-http");
        let metrics = Arc::new(grpc::GrpcMetrics::new());
        let addr = SocketAddr::from(([127, 0, 0, 1], free_port()));

        let server = tokio::spawn(serve_http(addr, state.clone(), metrics.clone()));
        wait_until_serving(addr).await;

        let health = get(&format!("http://{addr}/healthz")).await;
        assert_eq!(health.status(), reqwest::StatusCode::OK);
        assert_eq!(health.text().await.expect("health body"), "ok");

        let not_ready = get(&format!("http://{addr}/readyz")).await;
        assert_eq!(not_ready.status(), reqwest::StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(not_ready.text().await.expect("ready body"), "libvirt_down");

        state.set_libvirt_healthy(true);
        state.update_reconcile_time();
        let ready = get(&format!("http://{addr}/readyz")).await;
        assert_eq!(ready.status(), reqwest::StatusCode::OK);
        assert_eq!(ready.text().await.expect("ready body"), "ready");

        metrics.inc_requests();
        let rendered = get(&format!("http://{addr}/metrics")).await;
        assert_eq!(rendered.status(), reqwest::StatusCode::OK);
        let body = rendered.text().await.expect("metrics body");
        assert!(body.contains("orion_grpc_requests_total 1"));

        server.abort();
    }

    #[tokio::test]
    async fn serve_http_returns_when_port_is_taken() {
        let state = temp_state("serve-http-busy");
        let metrics = Arc::new(grpc::GrpcMetrics::new());
        let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind");
        let addr = listener.local_addr().expect("local addr");

        tokio::time::timeout(Duration::from_secs(5), serve_http(addr, state, metrics))
            .await
            .expect("serve_http must return when the port is busy");

        drop(listener);
    }
}
