use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use anyhow::{anyhow, Context, Result};
use serde::{Deserialize, Serialize};
use virt::{
    connect::Connect, domain::Domain, storage_pool::StoragePool, storage_vol::StorageVol, sys,
};

use crate::http_types::{ImageSource, NetworkPort};

const DEVICE_PERSIST_FLAGS: u32 = 1 | 2;
const UNDEFINE_NVRAM_FLAG: u32 = 4;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct DesiredInstance {
    pub instance_id: String,
    pub name: String,
    pub vcpus: u32,
    pub memory_mb: u32,
    pub disk_gb: u32,
    pub image_id: String,
    #[serde(default)]
    pub image_source_path: String,
    pub desired_state: InstanceState,
    pub generation: i64,
}

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
pub enum InstanceState {
    Running,
    #[default]
    Stopped,
    Paused,
    Crashed,
}

impl std::fmt::Display for InstanceState {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            InstanceState::Running => write!(f, "RUNNING"),
            InstanceState::Stopped => write!(f, "STOPPED"),
            InstanceState::Paused => write!(f, "PAUSED"),
            InstanceState::Crashed => write!(f, "CRASHED"),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ObservedInstance {
    pub instance_id: String,
    pub name: String,
    pub status: InstanceState,
    pub vcpus: u32,
    pub memory_mb: u32,
    pub disk_gb: u32,
    pub domain_name: String,
    pub generation: i64,
}

#[derive(Debug, Clone, Default)]
pub struct ReconcileStatus {
    pub last_reconcile_at: Option<Instant>,
    pub last_success_at: Option<Instant>,
    pub consecutive_errors: u32,
    pub circuit_open: bool,
    pub circuit_open_since: Option<Instant>,
}

impl ReconcileStatus {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn record_success(&mut self) {
        self.last_success_at = Some(Instant::now());
        self.consecutive_errors = 0;
        if self.circuit_open {
            self.circuit_open = false;
            self.circuit_open_since = None;
        }
    }

    pub fn record_error(&mut self) {
        self.consecutive_errors += 1;
        if self.consecutive_errors >= 5 {
            self.circuit_open = true;
            self.circuit_open_since = Some(Instant::now());
        }
    }

    pub fn can_reconcile(&self) -> bool {
        !self.circuit_open
    }

    pub fn circuit_breaker_cooldown() -> Duration {
        Duration::from_secs(30)
    }

    pub fn is_circuit_breaker_ready(&self) -> bool {
        if !self.circuit_open {
            return true;
        }
        if let Some(since) = self.circuit_open_since {
            return since.elapsed() >= Self::circuit_breaker_cooldown();
        }
        false
    }
}

#[derive(Debug, Clone, Default)]
pub struct DesiredState {
    pub instances: HashMap<String, DesiredInstance>,
    pub generation: i64,
}

#[derive(Debug, Clone, Default)]
pub struct ObservedState {
    pub instances: HashMap<String, ObservedInstance>,
}

pub const LIBVIRT_URI: &str = "qemu:///system";

pub fn open_libvirt() -> Result<Connect> {
    open_libvirt_uri(LIBVIRT_URI)
}

pub fn open_libvirt_uri(uri: &str) -> Result<Connect> {
    Connect::open(Some(uri)).map_err(|e| anyhow!("failed to open libvirt connection: {e}"))
}

pub fn resolve_image_path(storage_dir: &Path, image: &ImageSource) -> Result<PathBuf> {
    if !image.source_path.is_empty() {
        let p = PathBuf::from(&image.source_path);
        if p.exists() {
            return Ok(p);
        }
    }
    let cached = storage_dir.join(format!("{}.qcow2", image.id));
    if cached.exists() {
        return Ok(cached);
    }
    Err(anyhow!(
        "image {} not found at {} or cache",
        image.id,
        image.source_path
    ))
}

fn overlay_volume_xml(vol_name: &str, size_bytes: i64, backing_path: &Path) -> String {
    format!(
        "<volume type='file'>\
<name>{vol_name}</name>\
<capacity unit='b'>{size_bytes}</capacity>\
<target>\
<format type='qcow2'/>\
</target>\
<backingStore>\
<path>{}</path>\
<format type='qcow2'/>\
</backingStore>\
</volume>",
        backing_path.display()
    )
}

pub fn create_overlay_disk(
    conn: &Connect,
    storage_dir: &Path,
    disk_path: &Path,
    backing_path: &Path,
    disk_gb: u32,
) -> Result<PathBuf> {
    let pool = ensure_storage_pool(conn, storage_dir)?;
    let vol_name = disk_path
        .file_name()
        .and_then(|n| n.to_str())
        .unwrap_or("disk.qcow2");

    if let Ok(existing) = StorageVol::lookup_by_name(&pool, vol_name) {
        let _ = existing.delete(0);
    }

    let size_bytes = disk_gb as i64 * 1024 * 1024 * 1024;
    let xml = overlay_volume_xml(vol_name, size_bytes, backing_path);

    let vol = StorageVol::create_xml(&pool, &xml, 0)?;
    let path = vol
        .get_path()
        .map_err(|e| anyhow!("volume path error: {e}"))?;
    Ok(PathBuf::from(path))
}

pub fn delete_overlay_disk(_conn: &Connect, disk_path: &Path) -> Result<()> {
    if !disk_path.exists() {
        return Ok(());
    }
    std::fs::remove_file(disk_path).ok();
    Ok(())
}

pub fn ensure_domain_absent(conn: &Connect, domain_name: &str) -> Result<()> {
    if let Ok(domain) = Domain::lookup_by_name(conn, domain_name) {
        if domain.is_active().ok() == Some(true) {
            domain.destroy().ok();
        }
        domain.undefine_flags(UNDEFINE_NVRAM_FLAG).ok();
    }
    Ok(())
}

pub fn ensure_ovs_ready(ports: &[NetworkPort]) -> Result<()> {
    use std::process::Command;
    let br_int = std::path::Path::new("/sys/class/net/br-int");
    if !br_int.exists() {
        if !ports.is_empty() {
            return Err(anyhow!("OVS integration bridge br-int is required"));
        }
        return Ok(());
    }
    for port in ports {
        let out = Command::new("ovs-vsctl")
            .args(["--", "add-port", "br-int", &port.mac_address])
            .output();
        if let Err(e) = out {
            tracing::warn!(port_id = %port.id, error = %e, "ovs-vsctl failed");
        }
    }
    Ok(())
}

pub fn write_domain_xml(
    xml_path: &Path,
    domain_name: &str,
    disk_path: &Path,
    ports: &[NetworkPort],
    vcpus: u32,
    memory_mb: u32,
) -> Result<String> {
    let mut xml = format!(
        r#"<domain type='qemu'>
<name>{domain_name}</name>
<memory unit='MiB'>{memory_mb}</memory>
<vcpu placement='static'>{vcpus}</vcpu>
<os>
<type arch='x86_64' machine='pc'>hvm</type>
<boot dev='hd'/>
</os>
<devices>
<disk type='file' device='disk'>
<driver name='qemu' type='qcow2'/>
<source file='{}'/>
<target dev='vda' bus='virtio'/>
</disk>
<console type='pty'/>
<rng model='virtio'><backend model='random'>/dev/urandom</backend></rng>
"#,
        disk_path.display()
    );
    for port in ports {
        let dev = "vdc";
        xml.push_str(&format!(
            r#"<interface type='bridge'>
<source bridge='br-int'/>
<mac address='{}'/>
<virtualport type='openvswitch'/>
<target dev='{}'/>
<model type='virtio'/>
</interface>
"#,
            port.mac_address, dev
        ));
    }
    xml.push_str("</devices>\n</domain>");
    std::fs::write(xml_path, &xml)
        .with_context(|| format!("failed to write {}", xml_path.display()))?;
    Ok(xml)
}

pub fn next_disk_target(domain: &Domain) -> Result<String> {
    let xml = domain.get_xml_desc(0)?;
    let targets = find_disk_targets(&xml);
    let letters: Vec<char> = "vdbcedfghijklmnopqrstuvwxyz".chars().collect();
    for letter in &letters {
        let target = format!("vd{}", letter);
        if !targets.contains(&target) {
            return Ok(target);
        }
    }
    Err(anyhow!("no available virtio disk target for domain"))
}

fn find_disk_targets(xml: &str) -> Vec<String> {
    let mut targets = Vec::new();
    for line in xml.lines() {
        let line = line.trim();
        if line.starts_with("<target dev='") {
            if let Some(rest) = line.strip_prefix("<target dev='") {
                if let Some(dev) = rest.split('\'').next() {
                    targets.push(dev.to_string());
                }
            }
        }
    }
    targets
}

pub fn find_attached_disk_in_xml(
    xml: &str,
    _volume_id: &str,
    device_path: &str,
) -> Option<(String, String)> {
    let mut in_disk = false;
    let mut current_target = String::new();
    let mut current_source = String::new();

    for line in xml.lines() {
        let line = line.trim();
        if line == "<disk type='block' device='disk'>" || line.starts_with("<disk ") {
            in_disk = true;
            current_target.clear();
            current_source.clear();
        } else if line == "</disk>" && in_disk {
            if current_source == device_path && !current_target.is_empty() {
                return Some((current_target.clone(), current_source.clone()));
            }
            in_disk = false;
        } else if in_disk {
            if line.starts_with("<target dev='") {
                if let Some(dev) = line
                    .strip_prefix("<target dev='")
                    .and_then(|s| s.split('\'').next())
                {
                    current_target = dev.to_string();
                }
            } else if line.starts_with("<source dev='") {
                if let Some(dev) = line
                    .strip_prefix("<source dev='")
                    .and_then(|s| s.split('\'').next())
                {
                    current_source = dev.to_string();
                }
            }
        }
    }
    None
}

pub fn wait_for_detach(domain: &Domain, volume_id: &str, device_path: &str) -> Result<()> {
    for _ in 0..30 {
        std::thread::sleep(std::time::Duration::from_secs(1));
        let xml = domain.get_xml_desc(0)?;
        if find_attached_disk_in_xml(&xml, volume_id, device_path).is_none() {
            return Ok(());
        }
    }
    Err(anyhow!("volume did not detach within timeout"))
}

pub fn wait_for_attach(domain: &Domain, target: &str) -> Result<()> {
    for _ in 0..30 {
        std::thread::sleep(std::time::Duration::from_secs(1));
        let xml = domain.get_xml_desc(0)?;
        if xml.contains(&format!("<target dev='{}'", target)) {
            return Ok(());
        }
    }
    Err(anyhow!("volume did not attach within timeout"))
}

fn storage_pool_xml(pool_name: &str, target: &str) -> String {
    format!(
        "<pool type='dir'>\
<name>{pool_name}</name>\
<target><path>{target}</path></target>\
</pool>"
    )
}

pub fn ensure_storage_pool(conn: &Connect, dir: &Path) -> Result<StoragePool> {
    let target = dir.display().to_string();
    if let Ok(pool) = StoragePool::lookup_by_target_path(conn, &target) {
        pool.refresh(0)
            .map_err(|e| anyhow!("failed to refresh storage pool for {target}: {e}"))?;
        return Ok(pool);
    }
    std::fs::create_dir_all(dir).with_context(|| format!("failed to create {}", dir.display()))?;
    let pool_name = format!(
        "orion-agent-{}",
        uuid::Uuid::new_v4().to_string().replace("-", "")
    );
    let xml = storage_pool_xml(&pool_name, &target);
    let pool = match StoragePool::define_xml(conn, &xml, 0) {
        Ok(pool) => pool,
        Err(_) => StoragePool::lookup_by_name(conn, &pool_name)
            .map_err(|e| anyhow!("failed to define or lookup storage pool {pool_name}: {e}"))?,
    };
    if !pool
        .is_active()
        .map_err(|e| anyhow!("failed to inspect storage pool {pool_name}: {e}"))?
    {
        pool.create(0)
            .map_err(|e| anyhow!("failed to activate storage pool {pool_name}: {e}"))?;
    }
    pool.refresh(0)
        .map_err(|e| anyhow!("failed to refresh storage pool {pool_name}: {e}"))?;
    Ok(pool)
}

fn instance_state_from_libvirt(state: u32) -> InstanceState {
    match state {
        sys::VIR_DOMAIN_RUNNING => InstanceState::Running,
        sys::VIR_DOMAIN_PAUSED => InstanceState::Paused,
        sys::VIR_DOMAIN_SHUTDOWN | sys::VIR_DOMAIN_SHUTOFF => InstanceState::Stopped,
        _ => InstanceState::Crashed,
    }
}

fn observed_instance(name: String, state: u32, vcpus: u32, max_mem_kib: u64) -> ObservedInstance {
    ObservedInstance {
        instance_id: name.clone(),
        name: name.clone(),
        status: instance_state_from_libvirt(state),
        vcpus,
        memory_mb: (max_mem_kib / 1024) as u32,
        disk_gb: 0,
        domain_name: name,
        generation: 0,
    }
}

pub fn observe_all_instances(conn: &Connect) -> Result<ObservedState> {
    let names = conn.list_domains()?;
    let mut instances = HashMap::new();

    for id in names {
        if let Ok(domain) = Domain::lookup_by_id(conn, id) {
            if let Ok(info) = domain.get_info() {
                let name = domain.get_name().unwrap_or_default();
                let instance =
                    observed_instance(name, info.state, info.nr_virt_cpu as u32, info.max_mem);
                instances.insert(instance.instance_id.clone(), instance);
            }
        }
    }

    Ok(ObservedState { instances })
}

#[derive(Debug, Clone)]
pub enum ReconcileAction {
    Create { instance: DesiredInstance },
    Start { instance_id: String },
    Stop { instance_id: String },
    Delete { instance_id: String },
    NoAction,
}

pub fn compute_reconcile_actions(
    desired: &DesiredState,
    observed: &ObservedState,
) -> Vec<ReconcileAction> {
    let mut actions = Vec::new();

    for (id, desired_inst) in &desired.instances {
        match observed.instances.get(id) {
            Some(observed_inst) => {
                if observed_inst.status == InstanceState::Stopped
                    && desired_inst.desired_state == InstanceState::Running
                {
                    actions.push(ReconcileAction::Start {
                        instance_id: id.clone(),
                    });
                } else if observed_inst.status == InstanceState::Running
                    && desired_inst.desired_state == InstanceState::Stopped
                {
                    actions.push(ReconcileAction::Stop {
                        instance_id: id.clone(),
                    });
                }
            }
            None => {
                if desired_inst.desired_state == InstanceState::Running
                    || desired_inst.desired_state == InstanceState::Stopped
                {
                    actions.push(ReconcileAction::Create {
                        instance: desired_inst.clone(),
                    });
                }
            }
        }
    }

    for id in observed.instances.keys() {
        if !desired.instances.contains_key(id) {
            actions.push(ReconcileAction::Delete {
                instance_id: id.clone(),
            });
        }
    }

    if actions.is_empty() {
        actions.push(ReconcileAction::NoAction);
    }

    actions
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;

    const TEST_URI: &str = "test:///default";

    fn temp_dir(tag: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!(
            "orion-node-agent-domain-{tag}-{}",
            uuid::Uuid::new_v4()
        ));
        fs::create_dir_all(&dir).expect("create temp dir");
        dir
    }

    fn test_conn() -> Connect {
        open_libvirt_uri(TEST_URI).expect("open libvirt test driver")
    }

    fn unique_name(tag: &str) -> String {
        format!("orion-{tag}-{}", uuid::Uuid::new_v4())
    }

    fn define_domain(
        conn: &Connect,
        name: &str,
        vcpus: u32,
        memory_mib: u64,
        devices: &str,
    ) -> Domain {
        let xml = format!(
            "<domain type='test'>\
<name>{name}</name>\
<memory unit='MiB'>{memory_mib}</memory>\
<vcpu placement='static'>{vcpus}</vcpu>\
<os><type arch='x86_64' machine='pc'>hvm</type><boot dev='hd'/></os>\
<devices><console type='pty'/>{devices}</devices>\
</domain>"
        );
        Domain::define_xml(conn, &xml).expect("define domain")
    }

    fn desired_instance(id: &str, state: InstanceState) -> DesiredInstance {
        DesiredInstance {
            instance_id: id.to_string(),
            name: format!("name-{id}"),
            vcpus: 2,
            memory_mb: 512,
            disk_gb: 8,
            image_id: "img-1".to_string(),
            image_source_path: String::new(),
            desired_state: state,
            generation: 3,
        }
    }

    fn libvirt_observed(id: &str, status: InstanceState) -> ObservedInstance {
        ObservedInstance {
            instance_id: id.to_string(),
            name: format!("name-{id}"),
            status,
            vcpus: 2,
            memory_mb: 512,
            disk_gb: 0,
            domain_name: id.to_string(),
            generation: 0,
        }
    }

    #[test]
    fn instance_state_display_uses_upper_case_contract() {
        assert_eq!(InstanceState::Running.to_string(), "RUNNING");
        assert_eq!(InstanceState::Stopped.to_string(), "STOPPED");
        assert_eq!(InstanceState::Paused.to_string(), "PAUSED");
        assert_eq!(InstanceState::Crashed.to_string(), "CRASHED");
        assert_eq!(InstanceState::default(), InstanceState::Stopped);
    }

    #[test]
    fn desired_instance_round_trips_through_json() {
        let instance = desired_instance("inst-1", InstanceState::Running);
        let encoded = serde_json::to_string(&instance).expect("serialize");
        let decoded: DesiredInstance = serde_json::from_str(&encoded).expect("deserialize");
        assert_eq!(decoded.instance_id, "inst-1");
        assert_eq!(decoded.desired_state, InstanceState::Running);
        assert_eq!(decoded.generation, 3);
        assert_eq!(decoded.vcpus, 2);

        let without_path: DesiredInstance =
            serde_json::from_str(r#"{"instance_id":"i","name":"n","vcpus":1,"memory_mb":128,"disk_gb":1,"image_id":"img","desired_state":"Stopped","generation":1}"#)
                .expect("deserialize legacy payload");
        assert!(without_path.image_source_path.is_empty());
    }

    #[test]
    fn reconcile_status_opens_circuit_after_five_errors() {
        let mut status = ReconcileStatus::new();
        assert!(status.can_reconcile());

        for _ in 0..4 {
            status.record_error();
        }
        assert_eq!(status.consecutive_errors, 4);
        assert!(status.can_reconcile());
        assert!(!status.circuit_open);
        assert!(status.is_circuit_breaker_ready());

        status.record_error();
        assert_eq!(status.consecutive_errors, 5);
        assert!(status.circuit_open);
        assert!(!status.can_reconcile());
        assert!(status.circuit_open_since.is_some());
        assert!(!status.is_circuit_breaker_ready());
    }

    #[test]
    fn reconcile_status_success_resets_circuit() {
        let mut status = ReconcileStatus::new();
        for _ in 0..5 {
            status.record_error();
        }
        status.record_success();
        assert_eq!(status.consecutive_errors, 0);
        assert!(!status.circuit_open);
        assert!(status.circuit_open_since.is_none());
        assert!(status.last_success_at.is_some());
        assert!(status.can_reconcile());
        assert!(status.is_circuit_breaker_ready());
    }

    #[test]
    fn circuit_breaker_cooldown_is_thirty_seconds() {
        assert_eq!(
            ReconcileStatus::circuit_breaker_cooldown(),
            Duration::from_secs(30)
        );
    }

    #[test]
    fn resolve_image_path_prefers_existing_source_path() {
        let dir = temp_dir("image-source");
        let source = dir.join("uploaded.qcow2");
        fs::write(&source, b"image").expect("write image");
        let image = ImageSource {
            id: "img-1".to_string(),
            source_path: source.display().to_string(),
            source_url: String::new(),
            checksum_sha256: String::new(),
            size_bytes: 5,
        };
        let resolved = resolve_image_path(&dir, &image).expect("resolve source path");
        assert_eq!(resolved, source);
    }

    #[test]
    fn resolve_image_path_falls_back_to_cache() {
        let dir = temp_dir("image-cache");
        let cached = dir.join("img-2.qcow2");
        fs::write(&cached, b"image").expect("write cached image");
        let image = ImageSource {
            id: "img-2".to_string(),
            source_path: dir.join("does-not-exist.qcow2").display().to_string(),
            source_url: String::new(),
            checksum_sha256: String::new(),
            size_bytes: 5,
        };
        let resolved = resolve_image_path(&dir, &image).expect("resolve cached image");
        assert_eq!(resolved, cached);
    }

    #[test]
    fn resolve_image_path_reports_missing_image() {
        let dir = temp_dir("image-missing");
        let image = ImageSource {
            id: "img-3".to_string(),
            source_path: String::new(),
            source_url: String::new(),
            checksum_sha256: String::new(),
            size_bytes: 0,
        };
        let error = resolve_image_path(&dir, &image).expect_err("missing image must fail");
        assert!(error.to_string().contains("img-3"));
    }

    #[test]
    fn ensure_ovs_ready_accepts_empty_port_list() {
        assert!(ensure_ovs_ready(&[]).is_ok());
    }

    #[test]
    fn write_domain_xml_persists_domain_definition() {
        let dir = temp_dir("domain-xml");
        let xml_path = dir.join("domain.xml");
        let disk = dir.join("disk.qcow2");
        let ports = vec![
            NetworkPort {
                id: "port-1".to_string(),
                mac_address: "52:54:00:00:00:01".to_string(),
            },
            NetworkPort {
                id: "port-2".to_string(),
                mac_address: "52:54:00:00:00:02".to_string(),
            },
        ];

        let xml = write_domain_xml(&xml_path, "orion-dom", &disk, &ports, 4, 2048)
            .expect("write domain xml");

        assert!(xml.contains("<name>orion-dom</name>"));
        assert!(xml.contains("<memory unit='MiB'>2048</memory>"));
        assert!(xml.contains("<vcpu placement='static'>4</vcpu>"));
        assert!(xml.contains(&format!("<source file='{}'/>", disk.display())));
        assert_eq!(xml.matches("<interface type='bridge'>").count(), 2);
        assert!(xml.contains("<mac address='52:54:00:00:00:01'/>"));
        assert!(xml.contains("<mac address='52:54:00:00:00:02'/>"));
        assert!(xml.contains("<source bridge='br-int'/>"));
        assert!(xml.ends_with("</devices>\n</domain>"));
        assert_eq!(fs::read_to_string(&xml_path).expect("read xml"), xml);
    }

    #[test]
    fn write_domain_xml_without_ports_has_no_interface() {
        let dir = temp_dir("domain-xml-empty");
        let xml_path = dir.join("domain.xml");
        let xml = write_domain_xml(
            &xml_path,
            "orion-plain",
            &dir.join("disk.qcow2"),
            &[],
            1,
            512,
        )
        .expect("write domain xml");
        assert!(!xml.contains("<interface"));
        assert!(xml.contains("<console type='pty'/>"));
    }

    #[test]
    fn find_disk_targets_collects_target_devices() {
        let xml = "<domain>\n  <disk type='file'>\n    <target dev='vda' bus='virtio'/>\n  </disk>\n  <disk type='block'>\n    <target dev='vdb' bus='virtio'/>\n  </disk>\n</domain>";
        assert_eq!(find_disk_targets(xml), vec!["vda", "vdb"]);
        assert!(find_disk_targets("<domain></domain>").is_empty());
    }

    #[test]
    fn find_attached_disk_in_xml_matches_device_path() {
        let xml = "<domain>\n<disk type='block' device='disk'>\n<driver name='qemu' type='raw'/>\n<source dev='/dev/orion-vol-1'/>\n<target dev='vdc' bus='virtio'/>\n</disk>\n<disk type='file' device='disk'>\n<source file='/tmp/disk.qcow2'/>\n</disk>\n</domain>";

        assert_eq!(
            find_attached_disk_in_xml(xml, "vol-1", "/dev/orion-vol-1"),
            Some(("vdc".to_string(), "/dev/orion-vol-1".to_string()))
        );
        assert_eq!(find_attached_disk_in_xml(xml, "vol-1", "/dev/other"), None);
    }

    #[test]
    fn find_attached_disk_in_xml_requires_target_device() {
        let xml = "<domain>\n<disk type='block' device='disk'>\n<source dev='/dev/orion-vol-2'/>\n</disk>\n</domain>";
        assert_eq!(
            find_attached_disk_in_xml(xml, "vol-2", "/dev/orion-vol-2"),
            None
        );
    }

    #[test]
    fn compute_reconcile_actions_creates_missing_instances() {
        let mut desired = DesiredState::default();
        desired.instances.insert(
            "inst-1".to_string(),
            desired_instance("inst-1", InstanceState::Running),
        );
        desired.instances.insert(
            "inst-2".to_string(),
            desired_instance("inst-2", InstanceState::Stopped),
        );

        let actions = compute_reconcile_actions(&desired, &ObservedState::default());
        assert_eq!(actions.len(), 2);
        assert!(actions.iter().any(|action| matches!(
            action,
            ReconcileAction::Create { instance } if instance.instance_id == "inst-1"
        )));
        assert!(actions.iter().any(|action| matches!(
            action,
            ReconcileAction::Create { instance } if instance.instance_id == "inst-2"
        )));
    }

    #[test]
    fn compute_reconcile_actions_skips_paused_desired_without_observation() {
        let mut desired = DesiredState::default();
        desired.instances.insert(
            "inst-1".to_string(),
            desired_instance("inst-1", InstanceState::Paused),
        );
        let actions = compute_reconcile_actions(&desired, &ObservedState::default());
        assert!(matches!(actions.as_slice(), [ReconcileAction::NoAction]));
    }

    #[test]
    fn compute_reconcile_actions_starts_stopped_instances() {
        let mut desired = DesiredState::default();
        desired.instances.insert(
            "inst-1".to_string(),
            desired_instance("inst-1", InstanceState::Running),
        );
        let mut observed = ObservedState::default();
        observed.instances.insert(
            "inst-1".to_string(),
            libvirt_observed("inst-1", InstanceState::Stopped),
        );

        let actions = compute_reconcile_actions(&desired, &observed);
        assert!(matches!(
            actions.as_slice(),
            [ReconcileAction::Start { instance_id }] if instance_id == "inst-1"
        ));
    }

    #[test]
    fn compute_reconcile_actions_stops_running_instances() {
        let mut desired = DesiredState::default();
        desired.instances.insert(
            "inst-1".to_string(),
            desired_instance("inst-1", InstanceState::Stopped),
        );
        let mut observed = ObservedState::default();
        observed.instances.insert(
            "inst-1".to_string(),
            libvirt_observed("inst-1", InstanceState::Running),
        );

        let actions = compute_reconcile_actions(&desired, &observed);
        assert!(matches!(
            actions.as_slice(),
            [ReconcileAction::Stop { instance_id }] if instance_id == "inst-1"
        ));
    }

    #[test]
    fn compute_reconcile_actions_deletes_unknown_instances() {
        let mut observed = ObservedState::default();
        observed.instances.insert(
            "orphan".to_string(),
            libvirt_observed("orphan", InstanceState::Running),
        );

        let actions = compute_reconcile_actions(&DesiredState::default(), &observed);
        assert!(matches!(
            actions.as_slice(),
            [ReconcileAction::Delete { instance_id }] if instance_id == "orphan"
        ));
    }

    #[test]
    fn compute_reconcile_actions_reports_no_action_when_converged() {
        let mut desired = DesiredState::default();
        desired.instances.insert(
            "inst-1".to_string(),
            desired_instance("inst-1", InstanceState::Running),
        );
        let mut observed = ObservedState::default();
        observed.instances.insert(
            "inst-1".to_string(),
            libvirt_observed("inst-1", InstanceState::Running),
        );

        assert!(matches!(
            compute_reconcile_actions(&desired, &observed).as_slice(),
            [ReconcileAction::NoAction]
        ));
    }

    #[test]
    fn libvirt_domain_state_maps_to_instance_state() {
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_RUNNING),
            InstanceState::Running
        );
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_PAUSED),
            InstanceState::Paused
        );
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_SHUTDOWN),
            InstanceState::Stopped
        );
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_SHUTOFF),
            InstanceState::Stopped
        );
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_CRASHED),
            InstanceState::Crashed
        );
        assert_eq!(
            instance_state_from_libvirt(sys::VIR_DOMAIN_NOSTATE),
            InstanceState::Crashed
        );
    }

    #[test]
    fn observed_instance_converts_libvirt_fields() {
        let instance =
            observed_instance("dom-1".to_string(), sys::VIR_DOMAIN_RUNNING, 8, 4_194_304);
        assert_eq!(instance.instance_id, "dom-1");
        assert_eq!(instance.name, "dom-1");
        assert_eq!(instance.domain_name, "dom-1");
        assert_eq!(instance.status, InstanceState::Running);
        assert_eq!(instance.vcpus, 8);
        assert_eq!(instance.memory_mb, 4096);
        assert_eq!(instance.disk_gb, 0);
        assert_eq!(instance.generation, 0);
    }

    #[test]
    fn storage_pool_xml_describes_directory_pool() {
        let xml = storage_pool_xml("orion-agent-abc", "/var/tmp/orion");
        assert!(xml.contains("<pool type='dir'>"));
        assert!(xml.contains("<name>orion-agent-abc</name>"));
        assert!(xml.contains("<target><path>/var/tmp/orion</path></target>"));
    }

    #[test]
    fn overlay_volume_xml_describes_backing_store() {
        let xml = overlay_volume_xml("disk.qcow2", 1_073_741_824, Path::new("/images/base.qcow2"));
        assert!(xml.contains("<volume type='file'>"));
        assert!(xml.contains("<name>disk.qcow2</name>"));
        assert!(xml.contains("<capacity unit='b'>1073741824</capacity>"));
        assert!(xml.contains("<format type='qcow2'/>"));
        assert!(xml.contains("<path>/images/base.qcow2</path>"));
        assert!(xml.contains("<backingStore>"));
    }

    #[test]
    fn delete_overlay_disk_removes_existing_file() {
        let dir = temp_dir("delete-overlay");
        let disk = dir.join("disk.qcow2");
        fs::write(&disk, b"disk").expect("write disk");
        let conn = test_conn();

        delete_overlay_disk(&conn, &disk).expect("delete disk");
        assert!(!disk.exists());
        delete_overlay_disk(&conn, &disk).expect("delete missing disk is a no-op");
    }

    #[test]
    fn test_driver_connection_rejects_unknown_uri_scheme() {
        let error = open_libvirt_uri("orion-unknown:///nope").expect_err("invalid uri must fail");
        assert!(error
            .to_string()
            .contains("failed to open libvirt connection"));
    }

    #[test]
    fn observe_all_instances_reports_running_domain() {
        let conn = test_conn();
        let name = unique_name("observe");
        let domain = define_domain(&conn, &name, 2, 128, "");
        domain.create().expect("start domain");

        let observed = observe_all_instances(&conn).expect("observe domains");
        let instance = observed
            .instances
            .get(&name)
            .expect("running domain listed");
        assert_eq!(instance.status, InstanceState::Running);
        assert_eq!(instance.vcpus, 2);
        assert_eq!(instance.memory_mb, 128);

        domain.destroy().ok();
        domain.undefine().ok();
    }

    #[test]
    fn ensure_domain_absent_accepts_missing_domain() {
        let conn = test_conn();
        ensure_domain_absent(&conn, &unique_name("absent-missing"))
            .expect("removing a missing domain is a no-op");
    }

    #[test]
    fn ensure_domain_absent_stops_active_domain() {
        let conn = test_conn();
        let name = unique_name("absent-active");
        let domain = define_domain(&conn, &name, 1, 64, "");
        domain.create().expect("start domain");
        drop(domain);

        ensure_domain_absent(&conn, &name).expect("stop active domain");
        if let Ok(remaining) = Domain::lookup_by_name(&conn, &name) {
            assert!(!remaining.is_active().expect("inspect domain"));
            remaining.undefine().ok();
        }
    }

    #[test]
    fn ensure_domain_absent_accepts_inactive_domain() {
        let conn = test_conn();
        let name = unique_name("absent-inactive");
        let domain = define_domain(&conn, &name, 1, 64, "");
        drop(domain);

        ensure_domain_absent(&conn, &name).expect("inactive domain removal");
        if let Ok(remaining) = Domain::lookup_by_name(&conn, &name) {
            remaining.undefine().ok();
        }
    }

    #[test]
    fn ensure_storage_pool_defines_active_directory_pool() {
        let conn = test_conn();
        let dir = temp_dir("pool");
        let pool = ensure_storage_pool(&conn, &dir).expect("define storage pool");
        let name = pool.get_name().expect("pool name");
        assert!(name.starts_with("orion-agent-"));
        assert!(pool.is_active().expect("pool active"));
        assert!(pool.get_xml_desc(0).is_ok());
    }

    #[test]
    fn create_overlay_disk_creates_qcow2_volume_with_backing() {
        let conn = test_conn();
        let dir = temp_dir("overlay");
        let backing = dir.join("base.qcow2");
        fs::write(&backing, b"base").expect("write backing image");
        let disk_path = dir.join(format!("{}.qcow2", unique_name("overlay")));

        let created = create_overlay_disk(&conn, &dir, &disk_path, &backing, 1)
            .expect("create overlay volume");
        assert!(created.ends_with(disk_path.file_name().expect("file name")));
        assert!(created.starts_with(&dir));
    }

    #[test]
    fn next_disk_target_skips_used_targets() {
        let conn = test_conn();
        let extra = "<disk type='file' device='disk'><source file='/tmp/base.qcow2'/><target dev='vdv' bus='virtio'/></disk>";
        let domain = define_domain(&conn, &unique_name("target"), 1, 64, extra);

        let target = next_disk_target(&domain).expect("choose disk target");
        assert_eq!(target, "vdd");

        domain.undefine().ok();
    }

    #[test]
    fn wait_for_attach_returns_when_target_is_present() {
        let conn = test_conn();
        let extra = "<disk type='file' device='disk'><source file='/tmp/base.qcow2'/><target dev='vdb' bus='virtio'/></disk>";
        let domain = define_domain(&conn, &unique_name("wait-attach"), 1, 64, extra);

        wait_for_attach(&domain, "vdb").expect("target is already attached");

        domain.undefine().ok();
    }

    #[test]
    fn wait_for_detach_returns_when_device_is_absent() {
        let conn = test_conn();
        let domain = define_domain(&conn, &unique_name("wait-detach"), 1, 64, "");

        wait_for_detach(&domain, "vol-1", "/dev/orion-vol-1").expect("device is already detached");

        domain.undefine().ok();
    }
}
