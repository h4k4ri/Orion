use orion_plugin_sdk::relationship::{RelationshipHandler, RelationshipResponse};
use orion_plugin_sdk::resource::{ResourceHandler, ResourceResponse};
use orion_plugin_sdk::{
    new_plugin, Config, OrionError, Plugin, RelationshipRequest, ResourceRequest,
};
use serde_json::json;

fn config() -> Config {
    Config {
        id: "orion.io/test-plugin".to_string(),
        name: "Test Plugin".to_string(),
        version: "1.2.3".to_string(),
        vendor: "Orion".to_string(),
    }
}

fn echo_operation() -> orion_plugin_sdk::resource::ResourceOperation {
    Box::new(|request: ResourceRequest| {
        Ok(ResourceResponse::success(json!({
            "request_id": request.request_id,
            "provider_id": request.provider_id,
            "operation": request.operation,
        })))
    })
}

#[test]
fn new_plugin_exposes_its_configuration() {
    let plugin = new_plugin(config());
    let config = plugin.get_config();

    assert_eq!(config.id, "orion.io/test-plugin");
    assert_eq!(config.name, "Test Plugin");
    assert_eq!(config.version, "1.2.3");
    assert_eq!(config.vendor, "Orion");
}

#[test]
fn resource_builder_registers_handler_with_capabilities() {
    let plugin = Plugin::new(config());

    plugin
        .resource("orion.io/storage.volume", "v1")
        .handle("create", echo_operation())
        .handle("delete", echo_operation())
        .add_capability("snapshots", true)
        .add_capability("max_size", 4096)
        .add_capability("pool", "tank")
        .register();

    let handler = plugin
        .get_resource_handler("orion.io/storage.volume")
        .expect("resource handler must be registered");
    assert_eq!(handler.kind, "orion.io/storage.volume");
    assert_eq!(handler.version, "v1");
    assert_eq!(handler.operations.len(), 2);
    assert!(handler.operations.contains_key("create"));
    assert!(handler.operations.contains_key("delete"));
    assert_eq!(handler.capabilities["snapshots"], json!(true));
    assert_eq!(handler.capabilities["max_size"], json!(4096));
    assert_eq!(handler.capabilities["pool"], json!("tank"));

    assert!(plugin.get_resource_handler("orion.io/unknown").is_none());
}

#[test]
fn register_resource_replaces_same_kind() {
    let plugin = Plugin::new(config());

    plugin
        .resource("orion.io/storage.volume", "v1")
        .handle("create", echo_operation())
        .register();
    plugin
        .resource("orion.io/storage.volume", "v2")
        .handle("resize", echo_operation())
        .register();

    let resources = plugin.list_resources();
    assert_eq!(resources.len(), 1);
    let handler = plugin
        .get_resource_handler("orion.io/storage.volume")
        .unwrap();
    assert_eq!(handler.version, "v2");
    assert!(handler.operations.contains_key("resize"));
}

#[test]
fn relationship_builder_registers_handler_and_clones_share_state() {
    let plugin = Plugin::new(config());
    let clone = plugin.clone();

    clone
        .relationship("orion.io/attachment", "source")
        .handle(
            "attach",
            Box::new(|request: RelationshipRequest| {
                Ok(RelationshipResponse {
                    success: true,
                    result: Some(
                        serde_json::to_vec(&json!({
                            "source_id": request.source_id,
                            "target_id": request.target_id,
                            "operation": request.operation,
                        }))
                        .unwrap(),
                    ),
                    error: None,
                })
            }),
        )
        .register();

    let handler = plugin
        .get_relationship_handler("orion.io/attachment")
        .expect("relationship handler must be visible through clones");
    assert_eq!(handler.kind, "orion.io/attachment");
    assert_eq!(handler.role, "source");
    assert!(handler.operations.contains_key("attach"));
    assert_eq!(plugin.list_relationships().len(), 1);
    assert!(plugin
        .get_relationship_handler("orion.io/missing")
        .is_none());
}

#[test]
fn resource_handler_builder_holds_operations_and_capabilities() {
    let handler = ResourceHandler::new("orion.io/network", "v1")
        .operation("create", echo_operation())
        .capability("ipv6", json!(true));

    assert_eq!(handler.kind, "orion.io/network");
    assert_eq!(handler.version, "v1");
    assert_eq!(handler.capabilities["ipv6"], json!(true));

    let request = ResourceRequest {
        request_id: "req-7".to_string(),
        provider_id: "provider-7".to_string(),
        operation: "create".to_string(),
        payload: b"{}".to_vec(),
    };
    let response = (handler.operations["create"])(request).unwrap();
    assert!(response.success);
    let result: serde_json::Value =
        serde_json::from_slice(response.result.as_ref().unwrap()).unwrap();
    assert_eq!(result["request_id"], json!("req-7"));
}

#[test]
fn resource_request_decodes_json_payload() {
    #[derive(Debug, serde::Deserialize)]
    struct VolumeSpec {
        name: String,
        size: u64,
    }

    let request = ResourceRequest {
        request_id: "req-1".to_string(),
        provider_id: "provider-1".to_string(),
        operation: "create".to_string(),
        payload: br#"{"name":"vol","size":10}"#.to_vec(),
    };

    let decoded: VolumeSpec = request.payload_json().unwrap();
    assert_eq!(decoded.name, "vol");
    assert_eq!(decoded.size, 10);

    let wrong_shape = ResourceRequest {
        payload: br#"{"name":1,"size":10}"#.to_vec(),
        ..request
    };
    let error = wrong_shape.payload_json::<VolumeSpec>().unwrap_err();
    assert!(error.is_data(), "{error}");

    let malformed = ResourceRequest {
        payload: b"not-json".to_vec(),
        ..wrong_shape
    };
    let error = malformed.payload_json::<VolumeSpec>().unwrap_err();
    assert!(error.is_syntax(), "{error}");
}

#[test]
fn resource_response_success_and_error_variants() {
    let success = ResourceResponse::success(json!({"id": "vol-1"}));
    assert!(success.success);
    assert!(success.error.is_none());
    let decoded: serde_json::Value =
        serde_json::from_slice(success.result.as_ref().unwrap()).unwrap();
    assert_eq!(decoded["id"], json!("vol-1"));

    let unit = ResourceResponse::success(());
    assert_eq!(unit.result.as_deref(), Some(b"null".as_slice()));

    let failure = ResourceResponse::error("NOT_FOUND", "volume is missing");
    assert!(!failure.success);
    assert!(failure.result.is_none());
    let error = failure.error.unwrap();
    assert_eq!(error.code, "NOT_FOUND");
    assert_eq!(error.message, "volume is missing");
    assert!(error.details.is_empty());
}

#[test]
fn relationship_request_decodes_json_payload() {
    let request = RelationshipRequest {
        request_id: "req-2".to_string(),
        provider_id: "provider-2".to_string(),
        source_id: "source-2".to_string(),
        target_id: "target-2".to_string(),
        operation: "attach".to_string(),
        payload: br#"{"mode":"rw"}"#.to_vec(),
    };

    let decoded: serde_json::Value = request.payload_json().unwrap();
    assert_eq!(decoded["mode"], json!("rw"));

    let broken = RelationshipRequest {
        payload: b"{".to_vec(),
        ..request
    };
    assert!(broken.payload_json::<serde_json::Value>().is_err());
}

#[test]
fn relationship_handler_builder_holds_operations() {
    let handler = RelationshipHandler::new("orion.io/attachment", "target").operation(
        "detach",
        Box::new(|_request: RelationshipRequest| {
            Ok(RelationshipResponse {
                success: true,
                result: None,
                error: None,
            })
        }),
    );

    assert_eq!(handler.kind, "orion.io/attachment");
    assert_eq!(handler.role, "target");
    assert_eq!(handler.operations.len(), 1);
    let request = RelationshipRequest {
        request_id: String::new(),
        provider_id: String::new(),
        source_id: String::new(),
        target_id: String::new(),
        operation: "detach".to_string(),
        payload: Vec::new(),
    };
    let response = (handler.operations["detach"])(request).unwrap();
    assert!(response.success);
    assert!(response.result.is_none());
}

#[test]
fn orion_error_implements_display_and_error_traits() {
    let mut error = OrionError::new("RESOURCE_BUSY", "volume is locked");
    error
        .details
        .insert("volume_id".to_string(), "vol-1".to_string());

    assert_eq!(error.to_string(), "RESOURCE_BUSY: volume is locked");
    assert_eq!(error.details["volume_id"], "vol-1");
    assert!(format!("{error:?}").contains("RESOURCE_BUSY"));

    let boxed: Box<dyn std::error::Error> = Box::new(error.clone());
    assert!(boxed.source().is_none());
    assert_eq!(boxed.to_string(), "RESOURCE_BUSY: volume is locked");
    assert_eq!(error.code, "RESOURCE_BUSY");
    assert_eq!(error.message, "volume is locked");
}
