use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::thread;
use std::time::{Duration, Instant};

fn unique_state_dir(label: &str) -> PathBuf {
    static COUNTER: AtomicU64 = AtomicU64::new(0);
    let suffix = COUNTER.fetch_add(1, Ordering::Relaxed);
    let path = std::env::temp_dir().join(format!("{label}-{}-{suffix}", std::process::id()));
    let _ = std::fs::remove_dir_all(&path);
    path
}

fn free_port() -> u16 {
    TcpListener::bind("127.0.0.1:0")
        .expect("bind ephemeral port")
        .local_addr()
        .expect("ephemeral address")
        .port()
}

fn request(addr: &str, method: &str, path: &str, body: Option<&str>) -> std::io::Result<String> {
    let mut stream = TcpStream::connect(addr)?;
    stream.set_read_timeout(Some(Duration::from_secs(5)))?;
    let payload = body.unwrap_or("");
    let request = format!(
        "{method} {path} HTTP/1.1\r\nHost: {addr}\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{payload}",
        payload.len()
    );
    stream.write_all(request.as_bytes())?;
    let mut response = Vec::new();
    stream.read_to_end(&mut response)?;
    Ok(String::from_utf8_lossy(&response).into_owned())
}

fn body_of(response: &str) -> &str {
    response.split("\r\n\r\n").nth(1).unwrap_or("")
}

fn wait_until_ready(addr: &str) {
    let deadline = Instant::now() + Duration::from_secs(20);
    while Instant::now() < deadline {
        if let Ok(response) = request(addr, "GET", "/healthz", None) {
            if response.starts_with("HTTP/1.1 200") {
                return;
            }
        }
        thread::sleep(Duration::from_millis(50));
    }
    panic!("volume host agent did not become ready at {addr}");
}

struct AgentProcess {
    child: Option<Child>,
}

impl AgentProcess {
    fn spawn(state_dir: &PathBuf, http_port: u16, grpc_port: u16) -> Self {
        let child = Command::new(env!("CARGO_BIN_EXE_orion-volume-host-agent"))
            .env("ORION_VOLUME_BACKEND", "mock")
            .env("ORION_VOLUME_HOST_AGENT_STATE_DIR", state_dir)
            .env("ORION_NATS_URL", "nats://127.0.0.1:1")
            .env(
                "ORION_VOLUME_HOST_AGENT_LISTEN_ADDR",
                format!("127.0.0.1:{http_port}"),
            )
            .env(
                "ORION_VOLUME_HOST_AGENT_GRPC_ADDR",
                format!("127.0.0.1:{grpc_port}"),
            )
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .expect("spawn volume host agent");
        Self { child: Some(child) }
    }

    fn shutdown(&mut self) {
        let Some(mut child) = self.child.take() else {
            return;
        };
        let _ = Command::new("kill")
            .arg("-INT")
            .arg(child.id().to_string())
            .status();
        let status = child.wait().expect("wait for volume host agent");
        assert!(status.success(), "agent exited with {status}");
    }
}

impl Drop for AgentProcess {
    fn drop(&mut self) {
        if let Some(child) = self.child.as_mut() {
            let _ = child.kill();
            let _ = child.wait();
        }
    }
}

#[test]
fn agent_process_serves_volume_lifecycle_endpoints() {
    let state_dir = unique_state_dir("volume-agent-process");
    let http_port = free_port();
    let grpc_port = free_port();
    let addr = format!("127.0.0.1:{http_port}");
    let mut agent = AgentProcess::spawn(&state_dir, http_port, grpc_port);

    wait_until_ready(&addr);

    let health = request(&addr, "GET", "/healthz", None).expect("health request");
    assert!(health.starts_with("HTTP/1.1 200"));
    assert!(health.contains("\"status\":\"ok\""));
    assert!(health.contains("\"backend\":\"mock\""));

    let metrics = request(&addr, "GET", "/metrics", None).expect("metrics request");
    assert!(metrics.starts_with("HTTP/1.1 200"));
    assert!(metrics.contains("orion_volume_agent_operations_total"));

    let created = request(
        &addr,
        "POST",
        "/v1/volumes",
        Some(r#"{"volume_id":"vol_it","size_gb":3}"#),
    )
    .expect("create volume");
    assert!(created.starts_with("HTTP/1.1 201"));
    assert!(body_of(&created).contains("\"device_path\":\"/dev/mock/vol-it\""));

    let observed = request(&addr, "GET", "/v1/volumes/vol_it", None).expect("observe volume");
    assert!(observed.starts_with("HTTP/1.1 200"));
    assert!(body_of(&observed).contains("\"volume_id\":\"vol_it\""));

    let missing = request(&addr, "GET", "/v1/volumes/vol_missing", None).expect("missing volume");
    assert!(missing.starts_with("HTTP/1.1 404"));

    let deleted = request(&addr, "DELETE", "/v1/volumes/vol_it", None).expect("delete volume");
    assert!(deleted.starts_with("HTTP/1.1 204"));

    let gone = request(&addr, "GET", "/v1/volumes/vol_it", None).expect("deleted volume");
    assert!(gone.starts_with("HTTP/1.1 404"));

    agent.shutdown();
    let _ = std::fs::remove_dir_all(state_dir);
}
