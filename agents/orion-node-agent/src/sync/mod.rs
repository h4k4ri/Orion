use std::path::{Path, PathBuf};

use anyhow::{anyhow, Result};
use virt::connect::Connect;
use virt::domain::Domain;

use crate::http_types::{
    AttachVolumeRequest, BuildServerRequest, BuildServerResponse, DetachVolumeRequest,
    ServerStatusResponse,
};

pub const DEVICE_PERSIST_FLAGS: u32 = 1 | 2;

const ACTIVE_STATUS: &str = "active";
const SHUTOFF_STATUS: &str = "shutoff";

fn domain_name(server_id: &str) -> String {
    format!("orion-{server_id}")
}

fn disk_path_for(storage_dir: &Path, server_id: &str) -> PathBuf {
    storage_dir.join(format!("{server_id}.qcow2"))
}

fn xml_path_for(storage_dir: &Path, server_id: &str) -> PathBuf {
    storage_dir.join(format!("{server_id}.xml"))
}

fn status_label(active: bool) -> &'static str {
    if active {
        ACTIVE_STATUS
    } else {
        SHUTOFF_STATUS
    }
}

fn disk_xml(source: &str, target: &str) -> String {
    format!(
        "<disk type='block' device='disk'>\
<driver name='qemu' type='raw'/>\
<source dev='{}'/>\
<target dev='{}' bus='virtio'/>\
</disk>",
        source, target
    )
}

pub fn build_server_sync(
    storage_dir: &Path,
    req: BuildServerRequest,
) -> Result<BuildServerResponse> {
    let conn = crate::domain::open_libvirt()?;
    build_server_sync_with(&conn, storage_dir, req)
}

pub fn build_server_sync_with(
    conn: &Connect,
    storage_dir: &Path,
    req: BuildServerRequest,
) -> Result<BuildServerResponse> {
    let domain_name = domain_name(&req.server_id);
    let disk_path = disk_path_for(storage_dir, &req.server_id);
    let xml_path = xml_path_for(storage_dir, &req.server_id);

    if let Ok(domain) = Domain::lookup_by_name(conn, &domain_name) {
        if !domain.is_active().unwrap_or(false) {
            domain
                .create()
                .map_err(|e| anyhow!("failed to start existing domain {domain_name}: {e}"))?;
        }
        return Ok(BuildServerResponse {
            domain_name,
            status: ACTIVE_STATUS.to_string(),
            disk_path: disk_path.display().to_string(),
        });
    }
    let backing_path = crate::domain::resolve_image_path(storage_dir, &req.image)?;
    let disk_path = if disk_path.exists() {
        disk_path
    } else {
        crate::domain::create_overlay_disk(
            conn,
            storage_dir,
            &disk_path,
            &backing_path,
            req.disk_gb,
        )?
    };
    crate::domain::ensure_ovs_ready(&req.ports)?;
    let xml_str = crate::domain::write_domain_xml(
        &xml_path,
        &domain_name,
        &disk_path,
        &req.ports,
        req.vcpus,
        req.memory_mb,
    )?;
    let domain = Domain::define_xml(conn, &xml_str)
        .map_err(|e| anyhow!("failed to define domain {domain_name}: {e}"))?;

    domain
        .create()
        .map_err(|e| anyhow!("failed to start domain {domain_name}: {e}"))?;

    tracing::info!(
        server_id = %req.server_id,
        host_id = %req.host_id,
        domain_name = %domain_name,
        disk_path = %disk_path.display(),
        "libvirt domain started"
    );

    Ok(BuildServerResponse {
        domain_name,
        status: ACTIVE_STATUS.to_string(),
        disk_path: disk_path.display().to_string(),
    })
}

pub fn delete_server_sync(storage_dir: &Path, server_id: &str) -> Result<()> {
    let conn = crate::domain::open_libvirt()?;
    delete_server_sync_with(&conn, storage_dir, server_id)
}

pub fn delete_server_sync_with(conn: &Connect, storage_dir: &Path, server_id: &str) -> Result<()> {
    let domain_name = domain_name(server_id);
    let disk_path = disk_path_for(storage_dir, server_id);
    let xml_path = xml_path_for(storage_dir, server_id);

    crate::domain::ensure_domain_absent(conn, &domain_name)?;

    let _ = crate::domain::delete_overlay_disk(conn, &disk_path);
    let _ = std::fs::remove_file(disk_path);
    let _ = std::fs::remove_file(xml_path);
    Ok(())
}

pub fn get_server_sync(server_id: &str) -> Result<ServerStatusResponse> {
    let conn = crate::domain::open_libvirt()?;
    get_server_sync_with(&conn, server_id)
}

pub fn get_server_sync_with(conn: &Connect, server_id: &str) -> Result<ServerStatusResponse> {
    let domain_name = domain_name(server_id);
    let domain = Domain::lookup_by_name(conn, &domain_name)
        .map_err(|e| anyhow!("domain not found: {domain_name}: {e}"))?;

    let active = domain
        .is_active()
        .map_err(|e| anyhow!("failed to inspect domain {domain_name}: {e}"))?;

    Ok(ServerStatusResponse {
        server_id: server_id.to_string(),
        domain_name,
        status: status_label(active).to_string(),
    })
}

pub fn attach_volume_sync(server_id: &str, req: AttachVolumeRequest) -> Result<()> {
    let conn = crate::domain::open_libvirt()?;
    attach_volume_sync_with(&conn, server_id, req)
}

pub fn attach_volume_sync_with(
    conn: &Connect,
    server_id: &str,
    req: AttachVolumeRequest,
) -> Result<()> {
    let domain_name = domain_name(server_id);
    let domain = Domain::lookup_by_name(conn, &domain_name)
        .map_err(|e| anyhow!("domain {domain_name} not found: {e}"))?;

    let target = crate::domain::next_disk_target(&domain)?;
    tracing::info!(
        server_id,
        volume_id = %req.volume_id,
        device_path = %req.device_path,
        target = %target,
        "attaching volume"
    );

    domain
        .attach_device_flags(&disk_xml(&req.device_path, &target), DEVICE_PERSIST_FLAGS)
        .map(|_| ())
        .map_err(|e| anyhow!("failed to attach disk to {domain_name}: {e}"))
}

pub fn detach_volume_sync(server_id: &str, req: DetachVolumeRequest) -> Result<()> {
    let conn = crate::domain::open_libvirt()?;
    detach_volume_sync_with(&conn, server_id, req)
}

pub fn detach_volume_sync_with(
    conn: &Connect,
    server_id: &str,
    req: DetachVolumeRequest,
) -> Result<()> {
    let domain_name = domain_name(server_id);
    let domain = Domain::lookup_by_name(conn, &domain_name)
        .map_err(|e| anyhow!("domain {domain_name} not found: {e}"))?;

    let domain_xml = domain
        .get_xml_desc(0)
        .map_err(|e| anyhow!("failed to get XML for {domain_name}: {e}"))?;

    let Some((target, source)) =
        crate::domain::find_attached_disk_in_xml(&domain_xml, &req.volume_id, &req.device_path)
    else {
        tracing::info!(
            server_id,
            volume_id = %req.volume_id,
            device_path = %req.device_path,
            "volume already detached from domain"
        );
        return Ok(());
    };

    tracing::info!(
        server_id,
        volume_id = %req.volume_id,
        device_path = %req.device_path,
        target = %target,
        source = %source,
        "detaching volume"
    );

    domain
        .detach_device_flags(&disk_xml(&source, &target), DEVICE_PERSIST_FLAGS)
        .map(|_| ())
        .map_err(|e| anyhow!("failed to detach disk from {domain_name}: {e}"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::domain::open_libvirt_uri;
    use std::fs;

    const TEST_URI: &str = "test:///default";

    pub(super) fn temp_dir(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-sync-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        fs::create_dir_all(&dir).expect("create temp dir");
        dir
    }

    pub(super) fn test_conn() -> Connect {
        open_libvirt_uri(TEST_URI).expect("open libvirt test driver")
    }

    pub(super) fn unique_server_id(tag: &str) -> String {
        format!("{tag}{}", uuid::Uuid::new_v4().simple())
    }

    pub(super) fn build_request(server_id: &str, image_source_path: String) -> BuildServerRequest {
        BuildServerRequest {
            server_id: server_id.to_string(),
            host_id: "host-1".to_string(),
            name: "web".to_string(),
            image: crate::http_types::ImageSource {
                id: "img-1".to_string(),
                source_path: image_source_path,
                source_url: String::new(),
                checksum_sha256: String::new(),
                size_bytes: 0,
            },
            ports: vec![],
            vcpus: 2,
            memory_mb: 512,
            disk_gb: 1,
        }
    }

    pub(super) fn write_image(dir: &Path) -> PathBuf {
        let image = dir.join("base.qcow2");
        fs::write(&image, b"image").expect("write image");
        image
    }

    #[test]
    fn domain_and_paths_follow_orion_naming() {
        let dir = Path::new("/var/tmp/orion");
        assert_eq!(domain_name("abc"), "orion-abc");
        assert_eq!(
            disk_path_for(dir, "abc"),
            PathBuf::from("/var/tmp/orion/abc.qcow2")
        );
        assert_eq!(
            xml_path_for(dir, "abc"),
            PathBuf::from("/var/tmp/orion/abc.xml")
        );
    }

    #[test]
    fn status_label_maps_active_flag() {
        assert_eq!(status_label(true), "active");
        assert_eq!(status_label(false), "shutoff");
    }

    #[test]
    fn disk_xml_carries_source_and_target() {
        let xml = disk_xml("/dev/orion-vol-1", "vdb");
        assert!(xml.starts_with("<disk type='block' device='disk'>"));
        assert!(xml.contains("<driver name='qemu' type='raw'/>"));
        assert!(xml.contains("<source dev='/dev/orion-vol-1'/>"));
        assert!(xml.contains("<target dev='vdb' bus='virtio'/>"));
        assert!(xml.ends_with("</disk>"));

        let pretty = "<domain>\n<disk type='block' device='disk'>\n<driver name='qemu' type='raw'/>\n<source dev='/dev/orion-vol-1'/>\n<target dev='vdb' bus='virtio'/>\n</disk>\n</domain>";
        assert_eq!(
            crate::domain::find_attached_disk_in_xml(pretty, "vol", "/dev/orion-vol-1"),
            Some(("vdb".to_string(), "/dev/orion-vol-1".to_string()))
        );
    }
}

#[cfg(test)]
mod libvirt_tests {
    use super::tests::{build_request, temp_dir, test_conn, unique_server_id, write_image};
    use super::*;
    use std::fs;

    #[test]
    fn build_get_and_delete_instance_round_trip() {
        let conn = test_conn();
        let dir = temp_dir("round-trip");
        let image = write_image(&dir);
        let server_id = unique_server_id("rt");

        let built = build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, image.display().to_string()),
        )
        .expect("build instance");
        assert_eq!(built.domain_name, format!("orion-{server_id}"));
        assert_eq!(built.status, "active");
        assert!(built.disk_path.ends_with(&format!("{server_id}.qcow2")));
        assert!(dir.join(format!("{server_id}.xml")).exists());

        let status = get_server_sync_with(&conn, &server_id).expect("instance status");
        assert_eq!(status.server_id, server_id);
        assert_eq!(status.domain_name, format!("orion-{server_id}"));
        assert_eq!(status.status, "active");

        delete_server_sync_with(&conn, &dir, &server_id).expect("delete instance");
        assert!(!dir.join(format!("{server_id}.xml")).exists());
        match get_server_sync_with(&conn, &server_id) {
            Ok(status) => assert_eq!(status.status, "shutoff"),
            Err(error) => assert!(error.to_string().contains("domain not found")),
        }
    }

    #[test]
    fn build_server_sync_with_reuses_existing_domain() {
        let conn = test_conn();
        let dir = temp_dir("reuse");
        let image = write_image(&dir);
        let server_id = unique_server_id("reuse");

        build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, image.display().to_string()),
        )
        .expect("first build");

        let rebuilt = build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, image.display().to_string()),
        )
        .expect("second build reuses domain");
        assert_eq!(rebuilt.status, "active");
        assert_eq!(rebuilt.domain_name, format!("orion-{server_id}"));

        delete_server_sync_with(&conn, &dir, &server_id).ok();
    }

    #[test]
    fn build_server_sync_with_requires_resolvable_image() {
        let conn = test_conn();
        let dir = temp_dir("missing-image");
        let server_id = unique_server_id("missing");

        let error = build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, dir.join("absent.qcow2").display().to_string()),
        )
        .expect_err("image must exist");
        assert!(error.to_string().contains("img-1"));
    }

    #[test]
    fn get_server_sync_with_reports_missing_domain() {
        let conn = test_conn();
        let error = get_server_sync_with(&conn, &unique_server_id("missing"))
            .expect_err("unknown instance");
        assert!(error.to_string().contains("domain not found"));
    }

    #[test]
    fn attach_volume_sync_with_requires_domain() {
        let conn = test_conn();
        let error = attach_volume_sync_with(
            &conn,
            &unique_server_id("attach-missing"),
            AttachVolumeRequest {
                volume_id: "vol-1".to_string(),
                device_path: "/dev/orion-vol-1".to_string(),
            },
        )
        .expect_err("unknown instance");
        assert!(error.to_string().contains("not found"));
    }

    #[test]
    fn attach_volume_sync_with_reports_attach_failure() {
        let conn = test_conn();
        let dir = temp_dir("attach");
        let image = write_image(&dir);
        let server_id = unique_server_id("attach");
        build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, image.display().to_string()),
        )
        .expect("build instance");

        let error = attach_volume_sync_with(
            &conn,
            &server_id,
            AttachVolumeRequest {
                volume_id: "vol-1".to_string(),
                device_path: "/dev/orion-vol-1".to_string(),
            },
        )
        .expect_err("test driver rejects live device attach");
        assert!(error.to_string().contains("failed to attach disk"));

        delete_server_sync_with(&conn, &dir, &server_id).ok();
    }

    #[test]
    fn detach_volume_sync_with_is_noop_when_disk_is_not_attached() {
        let conn = test_conn();
        let dir = temp_dir("detach-noop");
        let image = write_image(&dir);
        let server_id = unique_server_id("detach-noop");
        build_server_sync_with(
            &conn,
            &dir,
            build_request(&server_id, image.display().to_string()),
        )
        .expect("build instance");

        detach_volume_sync_with(
            &conn,
            &server_id,
            DetachVolumeRequest {
                volume_id: "vol-1".to_string(),
                device_path: "/dev/orion-vol-1".to_string(),
            },
        )
        .expect("detaching an absent disk is a no-op");

        delete_server_sync_with(&conn, &dir, &server_id).ok();
    }

    #[test]
    fn detach_volume_sync_with_reports_detach_failure() {
        let conn = test_conn();
        let server_id = unique_server_id("detach");
        let xml = format!(
            "<domain type='test'>\
<name>orion-{server_id}</name>\
<memory unit='MiB'>128</memory>\
<vcpu placement='static'>1</vcpu>\
<os><type arch='x86_64' machine='pc'>hvm</type></os>\
<devices>\
<disk type='block' device='disk'>\
<driver name='qemu' type='raw'/>\
<source dev='/dev/orion-vol-1'/>\
<target dev='vdb' bus='virtio'/>\
</disk>\
<console type='pty'/>\
</devices>\
</domain>"
        );
        Domain::define_xml(&conn, &xml).expect("define domain");

        let error = detach_volume_sync_with(
            &conn,
            &server_id,
            DetachVolumeRequest {
                volume_id: "vol-1".to_string(),
                device_path: "/dev/orion-vol-1".to_string(),
            },
        )
        .expect_err("test driver rejects device detach");
        assert!(error.to_string().contains("failed to detach disk"));

        Domain::lookup_by_name(&conn, &format!("orion-{server_id}"))
            .expect("domain defined")
            .undefine()
            .ok();
    }

    #[test]
    fn delete_server_sync_with_removes_instance_files() {
        let conn = test_conn();
        let dir = temp_dir("delete-files");
        let server_id = unique_server_id("delete");
        let disk = dir.join(format!("{server_id}.qcow2"));
        let xml = dir.join(format!("{server_id}.xml"));
        fs::write(&disk, b"disk").expect("write disk");
        fs::write(&xml, b"xml").expect("write xml");

        delete_server_sync_with(&conn, &dir, &server_id).expect("delete instance");
        assert!(!disk.exists());
        assert!(!xml.exists());
    }
}
