use std::fs;
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use orion_host_kit::nats::jetstream::{ensure_default_streams, ensure_stream};
use orion_host_kit::nats::{
    STREAM_ORION_COMMANDS, STREAM_ORION_DESIRED_STATE, STREAM_ORION_EVENTS,
    SUBJECT_COMMAND_COMPUTE, SUBJECT_COMMAND_IMAGE, SUBJECT_COMMAND_NETWORK,
    SUBJECT_COMMAND_PLACEMENT, SUBJECT_COMMAND_VOLUME, SUBJECT_DESIRED_COMPUTE,
    SUBJECT_DESIRED_VOLUME, SUBJECT_EVENT_COMPUTE, SUBJECT_EVENT_IMAGE, SUBJECT_EVENT_NETWORK,
    SUBJECT_EVENT_PLACEMENT, SUBJECT_EVENT_VOLUME,
};

const STARTUP_ATTEMPTS: usize = 100;
const STARTUP_INTERVAL: Duration = Duration::from_millis(100);

struct NatsServer {
    child: Child,
    store_dir: PathBuf,
}

impl NatsServer {
    fn start() -> Option<(Self, String)> {
        let binary = find_nats_server()?;
        let port = free_port()?;
        let store_dir = std::env::temp_dir().join(format!(
            "orion-host-kit-nats-{}-{}",
            std::process::id(),
            unique_nanos()
        ));
        fs::create_dir_all(&store_dir).ok()?;
        let child = Command::new(binary)
            .arg("--addr")
            .arg("127.0.0.1")
            .arg("--port")
            .arg(port.to_string())
            .arg("--jetstream")
            .arg("--store_dir")
            .arg(&store_dir)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn()
            .ok()?;
        let url = format!("nats://127.0.0.1:{port}");
        Some((Self { child, store_dir }, url))
    }
}

impl Drop for NatsServer {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = fs::remove_dir_all(&self.store_dir);
    }
}

fn find_nats_server() -> Option<PathBuf> {
    let candidates = [
        "/usr/sbin/nats-server",
        "/usr/local/bin/nats-server",
        "/usr/bin/nats-server",
    ];
    for candidate in candidates {
        let path = PathBuf::from(candidate);
        if path.is_file() {
            return Some(path);
        }
    }
    let path_variable = std::env::var_os("PATH")?;
    for directory in std::env::split_paths(&path_variable) {
        let candidate = directory.join("nats-server");
        if candidate.is_file() {
            return Some(candidate);
        }
    }
    None
}

fn free_port() -> Option<u16> {
    let listener = std::net::TcpListener::bind("127.0.0.1:0").ok()?;
    Some(listener.local_addr().ok()?.port())
}

fn unique_nanos() -> u128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_nanos()
}

async fn connect_with_retry(url: &str) -> async_nats::Client {
    let mut last_error = None;
    for _ in 0..STARTUP_ATTEMPTS {
        match async_nats::connect(url).await {
            Ok(client) => return client,
            Err(error) => {
                last_error = Some(error);
                tokio::time::sleep(STARTUP_INTERVAL).await;
            }
        }
    }
    panic!("nats-server did not become ready at {url}: {last_error:?}");
}

async fn stream_subjects(client: &async_nats::Client, name: &str) -> Vec<String> {
    let jetstream = async_nats::jetstream::new(client.clone());
    let mut stream = jetstream
        .get_stream(name)
        .await
        .unwrap_or_else(|error| panic!("stream {name} is missing: {error}"));
    let mut subjects = stream
        .info()
        .await
        .unwrap_or_else(|error| panic!("stream {name} info failed: {error}"))
        .config
        .subjects
        .clone();
    subjects.sort();
    subjects
}

#[tokio::test]
async fn ensure_default_streams_creates_all_streams_and_is_idempotent() {
    let Some((server, url)) = NatsServer::start() else {
        eprintln!("skipping: nats-server binary is not available");
        return;
    };
    let client = connect_with_retry(&url).await;

    ensure_default_streams(&client)
        .await
        .expect("default streams must be created");

    let mut commands = vec![
        SUBJECT_COMMAND_COMPUTE,
        SUBJECT_COMMAND_NETWORK,
        SUBJECT_COMMAND_VOLUME,
        SUBJECT_COMMAND_IMAGE,
        SUBJECT_COMMAND_PLACEMENT,
    ];
    commands.sort();
    assert_eq!(
        stream_subjects(&client, STREAM_ORION_COMMANDS).await,
        commands
    );

    let mut events = vec![
        SUBJECT_EVENT_COMPUTE,
        SUBJECT_EVENT_NETWORK,
        SUBJECT_EVENT_VOLUME,
        SUBJECT_EVENT_IMAGE,
        SUBJECT_EVENT_PLACEMENT,
    ];
    events.sort();
    assert_eq!(stream_subjects(&client, STREAM_ORION_EVENTS).await, events);

    let mut desired = vec![SUBJECT_DESIRED_COMPUTE, SUBJECT_DESIRED_VOLUME];
    desired.sort();
    assert_eq!(
        stream_subjects(&client, STREAM_ORION_DESIRED_STATE).await,
        desired
    );

    ensure_default_streams(&client)
        .await
        .expect("re-running stream creation must be idempotent");
    drop(server);
}

#[tokio::test]
async fn ensure_stream_keeps_existing_configuration() {
    let Some((server, url)) = NatsServer::start() else {
        eprintln!("skipping: nats-server binary is not available");
        return;
    };
    let client = connect_with_retry(&url).await;

    ensure_stream(&client, "ORION_TEST", vec!["orion.test.>"])
        .await
        .expect("custom stream must be created");
    assert_eq!(
        stream_subjects(&client, "ORION_TEST").await,
        vec!["orion.test.>".to_string()]
    );

    ensure_stream(&client, "ORION_TEST", vec!["orion.other.>"])
        .await
        .expect("existing stream must be reused without error");
    assert_eq!(
        stream_subjects(&client, "ORION_TEST").await,
        vec!["orion.test.>".to_string()],
        "get_or_create must not rewrite an existing stream"
    );
    drop(server);
}

#[test]
fn stream_names_follow_the_public_contract() {
    assert_eq!(STREAM_ORION_COMMANDS, "ORION_COMMANDS");
    assert_eq!(STREAM_ORION_EVENTS, "ORION_EVENTS");
    assert_eq!(STREAM_ORION_DESIRED_STATE, "ORION_DESIRED_STATE");
    assert!(SUBJECT_COMMAND_COMPUTE.starts_with("orion.command.compute."));
    assert!(SUBJECT_EVENT_COMPUTE.starts_with("orion.event.compute."));
    assert!(SUBJECT_DESIRED_COMPUTE.starts_with("orion.desired.compute."));
}
