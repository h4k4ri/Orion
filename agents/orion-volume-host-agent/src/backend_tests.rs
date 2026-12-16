#[cfg(test)]
mod tests {
    use std::ffi::OsString;
    use std::fs;
    use std::os::unix::fs::PermissionsExt;
    use std::path::{Path, PathBuf};
    use std::sync::atomic::{AtomicU64, Ordering};
    use std::sync::{Mutex, MutexGuard};

    use crate::backend::{
        parse_backend, BackendType, CephBackend, LvmBackend, MockBackend, VolumeBackend,
        VolumeError, VolumeHandle, VolumeSpec,
    };

    static COMMAND_LOCK: Mutex<()> = Mutex::new(());

    struct CommandEnv {
        _guard: MutexGuard<'static, ()>,
        old_path: OsString,
        root: PathBuf,
        fail_flag: PathBuf,
        stderr_file: PathBuf,
        log_file: PathBuf,
    }

    impl CommandEnv {
        fn new(label: &str) -> Self {
            static COUNTER: AtomicU64 = AtomicU64::new(0);
            let guard = COMMAND_LOCK
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            let suffix = COUNTER.fetch_add(1, Ordering::Relaxed);
            let root =
                std::env::temp_dir().join(format!("orion-{label}-{}-{suffix}", std::process::id()));
            let _ = fs::remove_dir_all(&root);
            let bin_dir = root.join("bin");
            fs::create_dir_all(&bin_dir).expect("fake command directory");
            let fail_flag = root.join("fail");
            let stderr_file = root.join("stderr.txt");
            let log_file = root.join("commands.log");
            for name in ["lvcreate", "lvremove", "lvconvert", "rbd"] {
                let script = format!(
                    "#!/bin/sh\nprintf '%s %s\\n' \"{name}\" \"$*\" >> \"{}\"\nif [ -f \"{}\" ]; then\n  if [ -f \"{}\" ]; then cat \"{}\" >&2; fi\n  exit 1\nfi\nexit 0\n",
                    log_file.display(),
                    fail_flag.display(),
                    stderr_file.display(),
                    stderr_file.display()
                );
                let path = bin_dir.join(name);
                fs::write(&path, script).expect("fake command script");
                let mut permissions = fs::metadata(&path).expect("script metadata").permissions();
                permissions.set_mode(0o755);
                fs::set_permissions(&path, permissions).expect("script permissions");
            }
            let old_path = std::env::var_os("PATH").unwrap_or_default();
            let joined = std::env::join_paths(
                std::iter::once(bin_dir).chain(std::env::split_paths(&old_path)),
            )
            .expect("joined test PATH");
            std::env::set_var("PATH", joined);
            Self {
                _guard: guard,
                old_path,
                root,
                fail_flag,
                stderr_file,
                log_file,
            }
        }

        fn fail_with(&self, stderr: &str) {
            fs::write(&self.stderr_file, stderr).expect("fake stderr");
            fs::write(&self.fail_flag, b"fail").expect("fake fail flag");
        }

        fn fail_silently(&self) {
            let _ = fs::remove_file(&self.stderr_file);
            fs::write(&self.fail_flag, b"fail").expect("fake fail flag");
        }

        fn clear_failure(&self) {
            let _ = fs::remove_file(&self.fail_flag);
        }

        fn log(&self) -> Vec<String> {
            fs::read_to_string(&self.log_file)
                .map(|body| body.lines().map(str::to_string).collect())
                .unwrap_or_default()
        }

        fn state_dir(&self) -> PathBuf {
            let state_dir = self.root.join("state");
            fs::create_dir_all(&state_dir).expect("state directory");
            state_dir
        }
    }

    impl Drop for CommandEnv {
        fn drop(&mut self) {
            std::env::set_var("PATH", &self.old_path);
            let _ = fs::remove_dir_all(&self.root);
        }
    }

    fn touch(path: &Path) {
        fs::create_dir_all(path.parent().expect("device parent")).expect("device directory");
        fs::write(path, b"device").expect("device file");
    }

    fn lv_name(volume_id: &str) -> String {
        let suffix = volume_id
            .split_once('_')
            .map(|(_, tail)| tail)
            .unwrap_or(volume_id);
        format!("orion-{}", suffix.replace('_', "-"))
    }

    fn lvm_device_path(vg_name: &str, volume_id: &str) -> PathBuf {
        PathBuf::from(format!("/dev/{}/{}", vg_name, lv_name(volume_id)))
    }

    fn ceph_device_path(pool: &str, volume_id: &str) -> PathBuf {
        let suffix = volume_id
            .split_once('_')
            .map(|(_, tail)| tail)
            .unwrap_or(volume_id);
        PathBuf::from(format!("/dev/rbd/{}/{}", pool, suffix.replace('_', "-")))
    }

    fn spec(volume_id: &str, size_gb: i32, backend: BackendType) -> VolumeSpec {
        VolumeSpec {
            volume_id: volume_id.to_string(),
            size_gb,
            backend,
            pool: None,
        }
    }

    #[test]
    fn backend_selection_is_case_insensitive() {
        assert_eq!(parse_backend("CePh"), BackendType::Ceph);
        assert_eq!(parse_backend("mock"), BackendType::Mock);
        assert_eq!(parse_backend("unknown"), BackendType::LVM);
        assert_eq!(parse_backend("rbd"), BackendType::Ceph);
        assert_eq!(parse_backend("LVM"), BackendType::LVM);
        assert_eq!(parse_backend(""), BackendType::LVM);
    }

    #[test]
    fn backend_type_display_matches_contract_names() {
        assert_eq!(BackendType::LVM.to_string(), "lvm");
        assert_eq!(BackendType::Ceph.to_string(), "ceph");
        assert_eq!(BackendType::Mock.to_string(), "mock");
    }

    #[test]
    fn volume_error_predicates_and_messages() {
        let not_found = VolumeError::NotFound("vol_1".to_string());
        assert!(not_found.is_not_found());
        assert!(!not_found.is_already_exists());
        assert!(!not_found.is_retryable());
        assert_eq!(not_found.to_string(), "volume not found: vol_1");

        let exists = VolumeError::AlreadyExists("vol_1".to_string());
        assert!(exists.is_already_exists());
        assert!(!exists.is_not_found());
        assert!(!exists.is_retryable());
        assert_eq!(exists.to_string(), "volume already exists: vol_1");

        let unavailable = VolumeError::BackendUnavailable("ceph".to_string());
        assert!(unavailable.is_retryable());
        assert_eq!(unavailable.to_string(), "backend unavailable: ceph");

        let invalid = VolumeError::InvalidArgument("size".to_string());
        assert!(!invalid.is_retryable());
        assert_eq!(invalid.to_string(), "invalid argument: size");

        let failed = VolumeError::OperationFailed("boom".to_string());
        assert!(failed.is_retryable());
        assert_eq!(failed.to_string(), "operation failed: boom");
    }

    #[tokio::test]
    async fn mock_backend_is_idempotent_and_deletable() {
        let backend = MockBackend::new();
        let spec = spec("vol_123", 10, BackendType::Mock);
        let first = backend.create(&spec).await.expect("create");
        let second = backend.create(&spec).await.expect("idempotent create");
        assert_eq!(first, second);
        assert_eq!(backend.name(), "mock");
        assert_eq!(backend.backend_type(), BackendType::Mock);
        assert!(backend.exists("vol_123").await.expect("exists"));
        backend.delete("vol_123").await.expect("delete");
        assert!(!backend.exists("vol_123").await.expect("deleted"));
        assert!(backend.delete("vol_123").await.is_err());
    }

    #[tokio::test]
    async fn mock_backend_attach_detach_and_snapshot_flows() {
        let backend = MockBackend::default();
        let handle = backend
            .create(&spec("vol_1", 1, BackendType::Mock))
            .await
            .expect("create");
        assert_eq!(handle.device_path, "/dev/mock/vol-1");

        assert_eq!(
            backend.attach(&handle, "node-a").await.expect("attach"),
            handle.device_path
        );
        backend.detach(&handle, "node-a").await.expect("detach");

        let missing = VolumeHandle {
            volume_id: "vol_missing".to_string(),
            device_path: "/dev/mock/vol-missing".to_string(),
            backend: BackendType::Mock,
        };
        assert!(backend.attach(&missing, "node-a").await.is_err());
        assert!(backend.detach(&missing, "node-a").await.is_err());

        assert!(backend
            .create_snapshot("vol_missing", "snap_1")
            .await
            .is_err());
        backend
            .create_snapshot("vol_1", "snap_1")
            .await
            .expect("create snapshot");
        backend
            .restore_snapshot("vol_1", "snap_1")
            .await
            .expect("restore snapshot");
        backend
            .delete_snapshot("vol_1", "snap_1")
            .await
            .expect("delete snapshot");
        assert!(backend.delete_snapshot("vol_1", "snap_1").await.is_err());
        assert!(backend.restore_snapshot("vol_1", "snap_1").await.is_err());
    }

    #[tokio::test]
    async fn lvm_backend_rejects_non_positive_size() {
        let backend = LvmBackend::new("vg0".to_string(), std::env::temp_dir());

        for size in [0, -1] {
            let error = backend
                .create(&spec("vol_1", size, BackendType::LVM))
                .await
                .expect_err("invalid size");
            assert!(matches!(error, VolumeError::InvalidArgument(_)));
        }
    }

    #[tokio::test]
    async fn lvm_backend_short_circuits_existing_device() {
        let env = CommandEnv::new("lvm-existing");
        let vg_name = format!("../..{}", env.root.display());
        let backend = LvmBackend::new(vg_name.clone(), env.state_dir());
        let device_path = lvm_device_path(&vg_name, "vol_1");
        touch(&device_path);

        let handle = backend
            .create(&spec("vol_1", 4, BackendType::LVM))
            .await
            .expect("existing device");

        assert_eq!(handle.device_path, device_path.display().to_string());
        assert!(env.log().is_empty());
        assert_eq!(backend.name(), "lvm");
        assert_eq!(backend.backend_type(), BackendType::LVM);
    }

    #[tokio::test]
    async fn lvm_backend_covers_cli_and_state_flows() {
        let env = CommandEnv::new("lvm-flows");
        let state_dir = env.state_dir();
        let vg_name = format!("../..{}", env.root.display());
        let backend = LvmBackend::new(vg_name.clone(), state_dir.clone());

        let handle = backend
            .create(&spec("vol_1", 5, BackendType::LVM))
            .await
            .expect("create volume");
        assert_eq!(
            handle.device_path,
            lvm_device_path(&vg_name, "vol_1").display().to_string()
        );
        let marker = fs::read_to_string(state_dir.join("vol_1.json")).expect("state marker");
        assert!(marker.contains("\"volume_id\":\"vol_1\""));
        assert!(marker.contains(&handle.device_path));
        let log = env.log();
        assert!(log.iter().any(|line| line.starts_with("lvcreate ")
            && line.contains("5G")
            && line.contains("orion-1")));

        touch(&lvm_device_path(&vg_name, "vol_1"));
        let calls_before = env.log().len();
        let again = backend
            .create(&spec("vol_1", 5, BackendType::LVM))
            .await
            .expect("existing volume");
        assert_eq!(again, handle);
        assert_eq!(env.log().len(), calls_before);

        assert_eq!(
            backend
                .attach(&handle, "node-a")
                .await
                .expect("attach volume"),
            handle.device_path
        );
        backend
            .detach(&handle, "node-a")
            .await
            .expect("detach volume");
        let detached = VolumeHandle {
            volume_id: "vol_missing".to_string(),
            device_path: lvm_device_path(&vg_name, "vol_missing")
                .display()
                .to_string(),
            backend: BackendType::LVM,
        };
        assert!(backend.attach(&detached, "node-a").await.is_err());
        assert!(backend.detach(&detached, "node-a").await.is_err());

        assert!(backend.exists("vol_1").await.expect("volume exists"));
        assert!(!backend.exists("vol_missing").await.expect("volume absent"));

        backend.delete("vol_1").await.expect("delete volume");
        assert!(!state_dir.join("vol_1.json").exists());
        assert!(env
            .log()
            .iter()
            .any(|line| line.starts_with("lvremove ") && line.contains("orion-1")));
        assert!(backend.delete("vol_never").await.is_err());

        touch(&lvm_device_path(&vg_name, "origin"));
        backend
            .create_snapshot("origin", "snap")
            .await
            .expect("create snapshot");
        touch(&lvm_device_path(&vg_name, "snap"));
        let calls_before = env.log().len();
        backend
            .create_snapshot("origin", "snap")
            .await
            .expect("existing snapshot");
        assert_eq!(env.log().len(), calls_before);
        backend
            .delete_snapshot("origin", "snap")
            .await
            .expect("delete snapshot");
        assert!(backend.delete_snapshot("origin", "absent").await.is_err());
        backend
            .restore_snapshot("origin", "snap")
            .await
            .expect("restore snapshot");
        assert!(backend.restore_snapshot("absent", "snap").await.is_err());
        assert!(backend.create_snapshot("absent", "snap").await.is_err());
        assert!(env
            .log()
            .iter()
            .any(|line| line.starts_with("lvconvert ") && line.contains("--merge")));

        env.fail_with("boom");
        let error = backend
            .create(&spec("vol_fail", 1, BackendType::LVM))
            .await
            .expect_err("command failure");
        assert!(error.is_retryable());
        assert!(error.to_string().contains("stderr=boom"));

        env.fail_silently();
        let error = backend
            .create(&spec("vol_fail", 1, BackendType::LVM))
            .await
            .expect_err("silent command failure");
        assert!(error.to_string().contains("command failed"));
        env.clear_failure();
    }

    #[tokio::test]
    async fn ceph_backend_rejects_non_positive_size() {
        let backend = CephBackend::new("orion".to_string(), std::env::temp_dir());

        let error = backend
            .create(&spec("vol_1", 0, BackendType::Ceph))
            .await
            .expect_err("invalid size");

        assert!(error.to_string().contains("positive"));
    }

    #[tokio::test]
    async fn ceph_backend_short_circuits_existing_device() {
        let env = CommandEnv::new("ceph-existing");
        let pool = format!("../../..{}", env.root.display());
        let backend = CephBackend::new(pool.clone(), env.state_dir());
        let device_path = ceph_device_path(&pool, "vol1");
        touch(&device_path);

        let handle = backend
            .create(&spec("vol1", 2, BackendType::Ceph))
            .await
            .expect("existing device");

        assert_eq!(handle.device_path, device_path.display().to_string());
        assert!(env.log().is_empty());
        assert_eq!(backend.name(), "ceph");
        assert_eq!(backend.backend_type(), BackendType::Ceph);
    }

    #[tokio::test]
    async fn ceph_backend_covers_cli_and_marker_flows() {
        let env = CommandEnv::new("ceph-flows");
        let state_dir = env.state_dir();
        let pool = format!("../../..{}", env.root.display());
        let backend =
            CephBackend::new(pool.clone(), state_dir.clone()).with_namespace("ns1".into());

        let handle = backend
            .create(&spec("vol2", 2, BackendType::Ceph))
            .await
            .expect("create volume");
        assert_eq!(
            handle.device_path,
            ceph_device_path(&pool, "vol2").display().to_string()
        );
        let marker = fs::read_to_string(state_dir.join("ceph-vol2.json")).expect("state marker");
        assert!(marker.contains("\"rbd_name\":\"vol2\""));
        assert!(marker.contains(&format!("\"pool\":\"{pool}\"")));
        let log = env.log();
        assert!(log.iter().any(|line| line.starts_with("rbd ")
            && line.contains("--namespace ns1")
            && line.contains("create")));

        touch(&ceph_device_path(&pool, "vol2"));
        let calls_before = env.log().len();
        let again = backend
            .create(&spec("vol2", 2, BackendType::Ceph))
            .await
            .expect("existing volume");
        assert_eq!(again, handle);
        assert_eq!(env.log().len(), calls_before);

        assert_eq!(
            backend.attach(&handle, "node-a").await.expect("attach"),
            handle.device_path
        );
        assert!(backend.exists("vol2").await.expect("volume exists"));

        env.fail_with("already mapped");
        backend
            .attach(&handle, "node-a")
            .await
            .expect("attach ignores already mapped");
        env.fail_with("not mapped");
        backend
            .detach(&handle, "node-a")
            .await
            .expect("detach ignores not mapped");
        env.fail_silently();
        assert!(backend.attach(&handle, "node-a").await.is_err());
        assert!(backend.detach(&handle, "node-a").await.is_err());
        assert!(!backend.exists("vol2").await.expect("status failure"));
        env.clear_failure();

        backend.delete("vol2").await.expect("delete volume");
        assert!(!state_dir.join("ceph-vol2.json").exists());
        env.fail_silently();
        assert!(backend.delete("vol2").await.is_err());
        env.clear_failure();

        backend
            .create_snapshot("vol2", "snap1")
            .await
            .expect("create snapshot");
        backend
            .delete_snapshot("vol2", "snap1")
            .await
            .expect("delete snapshot");
        backend
            .restore_snapshot("vol2", "snap1")
            .await
            .expect("restore snapshot");
        env.fail_with("snapshot boom");
        assert!(backend.create_snapshot("vol2", "snap1").await.is_err());
        assert!(backend.delete_snapshot("vol2", "snap1").await.is_err());
        assert!(backend.restore_snapshot("vol2", "snap1").await.is_err());
        env.clear_failure();
    }
}
