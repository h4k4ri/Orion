use std::{path::Path, process::Command};

use anyhow::{anyhow, Context, Result};

use super::NetworkBackend;

#[derive(Debug, Clone)]
pub struct OvsBackend {
    bridge: String,
}

impl OvsBackend {
    pub fn new(bridge: String) -> Self {
        Self { bridge }
    }
}

impl NetworkBackend for OvsBackend {
    fn name(&self) -> &'static str {
        "ovs"
    }

    fn ensure_integration_bridge(&self, allow_missing: bool) -> Result<bool> {
        let bridge_path = Path::new("/sys/class/net").join(&self.bridge);
        if bridge_path.exists() {
            return Ok(true);
        }
        if allow_missing {
            return Ok(false);
        }
        let output = Command::new("ovs-vsctl")
            .arg("--may-exist")
            .arg("add-br")
            .arg(&self.bridge)
            .output()
            .context("failed to execute ovs-vsctl")?;
        if !output.status.success() {
            return Err(anyhow!(
                "failed to ensure OVS integration bridge {}: {}",
                self.bridge,
                String::from_utf8_lossy(&output.stderr).trim()
            ));
        }
        Ok(bridge_path.exists())
    }
}

#[cfg(test)]
mod tests {
    use std::ffi::OsString;
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use std::path::PathBuf;

    use super::*;

    struct FakeOvsPath {
        old_path: OsString,
        root: PathBuf,
    }

    impl FakeOvsPath {
        fn new() -> Self {
            let root = std::env::temp_dir().join(format!("orion-ovs-{}", std::process::id()));
            let _ = fs::remove_dir_all(&root);
            fs::create_dir_all(&root).expect("fake ovs directory");
            let log = root.join("ovs.log");
            let fail_flag = root.join("fail");
            let script = format!(
                "#!/bin/sh\necho \"$*\" >> \"{}\"\nif [ -f \"{}\" ]; then echo \"ovs boom\" >&2; exit 1; fi\nexit 0\n",
                log.display(),
                fail_flag.display()
            );
            let path = root.join("ovs-vsctl");
            fs::write(&path, script).expect("fake ovs script");
            let mut permissions = fs::metadata(&path).expect("script metadata").permissions();
            permissions.set_mode(0o755);
            fs::set_permissions(&path, permissions).expect("script permissions");
            let old_path = std::env::var_os("PATH").unwrap_or_default();
            let joined = std::env::join_paths(
                std::iter::once(root.clone()).chain(std::env::split_paths(&old_path)),
            )
            .expect("joined test PATH");
            std::env::set_var("PATH", joined);
            Self { old_path, root }
        }

        fn set_failure(&self) {
            fs::write(self.root.join("fail"), b"fail").expect("fail flag");
        }

        fn log(&self) -> String {
            fs::read_to_string(self.root.join("ovs.log")).unwrap_or_default()
        }
    }

    impl Drop for FakeOvsPath {
        fn drop(&mut self) {
            std::env::set_var("PATH", &self.old_path);
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    #[test]
    fn reports_existing_interface_as_ready() {
        let backend = OvsBackend::new("lo".to_string());

        assert_eq!(backend.name(), "ovs");
        assert!(backend
            .ensure_integration_bridge(false)
            .expect("existing bridge"));
    }

    #[test]
    fn missing_bridge_is_allowed_when_ports_do_not_require_it() {
        let backend = OvsBackend::new(format!(
            "orion-missing-bridge-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map(|value| value.as_nanos())
                .unwrap_or_default()
        ));

        assert!(!backend
            .ensure_integration_bridge(true)
            .expect("allowed missing bridge"));
    }

    #[test]
    fn missing_bridge_is_created_through_ovs_vsctl() {
        let fake = FakeOvsPath::new();
        let backend = OvsBackend::new(format!("orion-fake-bridge-{}", std::process::id()));

        assert!(!backend
            .ensure_integration_bridge(false)
            .expect("bridge probe"));
        assert!(fake.log().contains("--may-exist add-br"));

        fake.set_failure();
        let error = backend
            .ensure_integration_bridge(false)
            .expect_err("ovs failure");
        assert!(error
            .to_string()
            .contains("failed to ensure OVS integration bridge"));
        assert!(error.to_string().contains("ovs boom"));
    }
}
