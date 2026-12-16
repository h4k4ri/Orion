use std::env;
use std::ffi::OsString;
use std::fs;
use std::path::PathBuf;
use std::sync::Mutex;
use std::time::{SystemTime, UNIX_EPOCH};

use orion_host_kit::tls::server_tls_config_from_env;

const VARS: [&str; 3] = [
    "ORION_TLS_CERT_FILE",
    "ORION_TLS_KEY_FILE",
    "ORION_TLS_CA_FILE",
];

static ENV_LOCK: Mutex<()> = Mutex::new(());

struct EnvScope {
    saved: Vec<(&'static str, Option<OsString>)>,
}

impl EnvScope {
    fn clear() -> Self {
        let saved = VARS
            .iter()
            .map(|name| (*name, env::var_os(name)))
            .collect::<Vec<_>>();
        for name in VARS {
            env::remove_var(name);
        }
        Self { saved }
    }
}

impl Drop for EnvScope {
    fn drop(&mut self) {
        for (name, value) in self.saved.drain(..) {
            match value {
                Some(value) => env::set_var(name, value),
                None => env::remove_var(name),
            }
        }
    }
}

struct TempDir(PathBuf);

impl TempDir {
    fn new() -> Self {
        let path = env::temp_dir().join(format!(
            "orion-host-kit-tls-{}-{}",
            std::process::id(),
            unique_nanos()
        ));
        fs::create_dir_all(&path).unwrap();
        Self(path)
    }

    fn write(&self, name: &str, contents: &[u8]) -> String {
        let path = self.0.join(name);
        fs::write(&path, contents).unwrap();
        path.to_string_lossy().into_owned()
    }

    fn missing(&self, name: &str) -> String {
        self.0.join(name).to_string_lossy().into_owned()
    }
}

impl Drop for TempDir {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}

fn unique_nanos() -> u128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_nanos()
}

fn expect_error(result: anyhow::Result<Option<tonic::transport::ServerTlsConfig>>) -> String {
    match result {
        Ok(_) => panic!("expected TLS configuration to fail"),
        Err(error) => error.to_string(),
    }
}

#[test]
fn empty_environment_disables_tls() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();

    match server_tls_config_from_env() {
        Ok(None) => {}
        Ok(Some(_)) => panic!("TLS must stay disabled without env vars"),
        Err(error) => panic!("TLS must stay disabled without env vars: {error}"),
    }
}

#[test]
fn partial_environment_is_rejected() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();
    let dir = TempDir::new();
    let cert = dir.write("cert.pem", b"certificate");

    env::set_var("ORION_TLS_CERT_FILE", &cert);

    let message = expect_error(server_tls_config_from_env());
    assert!(message.contains("required for agent mTLS"), "{message}");
    assert!(message.contains("ORION_TLS_KEY_FILE"), "{message}");
}

#[test]
fn missing_certificate_file_reports_context() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();
    let dir = TempDir::new();
    let cert = dir.missing("cert.pem");
    let key = dir.write("key.pem", b"key");
    let ca = dir.write("ca.pem", b"ca");

    env::set_var("ORION_TLS_CERT_FILE", &cert);
    env::set_var("ORION_TLS_KEY_FILE", &key);
    env::set_var("ORION_TLS_CA_FILE", &ca);

    let message = expect_error(server_tls_config_from_env());
    assert!(message.contains("read TLS certificate"), "{message}");
    assert!(message.contains(&cert), "{message}");
}

#[test]
fn missing_key_file_reports_context() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();
    let dir = TempDir::new();
    let cert = dir.write("cert.pem", b"certificate");
    let key = dir.missing("key.pem");
    let ca = dir.write("ca.pem", b"ca");

    env::set_var("ORION_TLS_CERT_FILE", &cert);
    env::set_var("ORION_TLS_KEY_FILE", &key);
    env::set_var("ORION_TLS_CA_FILE", &ca);

    let message = expect_error(server_tls_config_from_env());
    assert!(message.contains("read TLS key"), "{message}");
}

#[test]
fn missing_ca_file_reports_context() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();
    let dir = TempDir::new();
    let cert = dir.write("cert.pem", b"certificate");
    let key = dir.write("key.pem", b"key");
    let ca = dir.missing("ca.pem");

    env::set_var("ORION_TLS_CERT_FILE", &cert);
    env::set_var("ORION_TLS_KEY_FILE", &key);
    env::set_var("ORION_TLS_CA_FILE", &ca);

    let message = expect_error(server_tls_config_from_env());
    assert!(message.contains("read TLS CA"), "{message}");
}

#[test]
fn complete_environment_builds_mutual_tls_config() {
    let _lock = ENV_LOCK.lock().unwrap_or_else(|error| error.into_inner());
    let _scope = EnvScope::clear();
    let dir = TempDir::new();
    let cert = dir.write(
        "cert.pem",
        b"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
    );
    let key = dir.write(
        "key.pem",
        b"-----BEGIN PRIVATE KEY-----\nMIIB\n-----END PRIVATE KEY-----\n",
    );
    let ca = dir.write(
        "ca.pem",
        b"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
    );

    env::set_var("ORION_TLS_CERT_FILE", &cert);
    env::set_var("ORION_TLS_KEY_FILE", &key);
    env::set_var("ORION_TLS_CA_FILE", &ca);

    match server_tls_config_from_env() {
        Ok(Some(_)) => {}
        Ok(None) => panic!("complete configuration must enable TLS"),
        Err(error) => panic!("complete configuration must enable TLS: {error}"),
    }
}
