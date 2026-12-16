use crate::proto::plugin::v1::plugin_executor_server::{PluginExecutor, PluginExecutorServer};
use crate::proto::plugin::v1::{self as pb, OrionError as ProtoError};
use crate::{Plugin, RelationshipRequest, ResourceRequest};
use prost_types::{value::Kind, ListValue, Struct, Value};
use serde_json::{Map, Number, Value as JsonValue};
use std::collections::{BTreeMap, HashMap};
use std::net::SocketAddr;
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Arc,
};
use tokio::sync::Mutex;
use tonic::{Request, Response, Status};

#[derive(Clone)]
pub struct Server {
    plugin: Plugin,
    address: String,
}

impl Server {
    pub fn new(plugin: Plugin, address: impl Into<String>) -> Self {
        Self {
            plugin,
            address: address.into(),
        }
    }

    pub async fn serve(self) -> anyhow::Result<()> {
        let address = normalize_address(&self.address)?.parse::<SocketAddr>()?;
        let service = ExecutorService::new(self.plugin.clone());
        println!("Starting Orion plugin server on {}", address);
        println!(
            "Plugin: {} v{}",
            self.plugin.get_config().name,
            self.plugin.get_config().version
        );

        tonic::transport::Server::builder()
            .add_service(PluginExecutorServer::new(service))
            .serve(address)
            .await?;
        Ok(())
    }
}

pub async fn run(plugin: Plugin, address: impl Into<String>) -> anyhow::Result<()> {
    Server::new(plugin, address).serve().await
}

fn normalize_address(address: &str) -> anyhow::Result<String> {
    if address.starts_with(':') {
        return Ok(format!("[::]{}", address));
    }
    if address.is_empty() {
        anyhow::bail!("server address cannot be empty");
    }
    Ok(address.to_string())
}

#[derive(Clone)]
struct ExecutorService {
    plugin: Plugin,
    operations: Arc<Mutex<HashMap<String, pb::OperationStatus>>>,
    cancellations: Arc<Mutex<HashMap<String, Arc<AtomicBool>>>>,
}

impl ExecutorService {
    fn new(plugin: Plugin) -> Self {
        Self {
            plugin,
            operations: Arc::new(Mutex::new(HashMap::new())),
            cancellations: Arc::new(Mutex::new(HashMap::new())),
        }
    }

    async fn invoke_inner(&self, request: pb::InvokeRequest) -> pb::InvokeResponse {
        let payload = struct_to_json_bytes(request.payload.as_ref());

        if let Some(handler) = self.plugin.get_resource_handler(&request.resource) {
            let Some(operation) = handler.operations.get(&request.operation) else {
                return error_response(
                    &request.request_id,
                    "NOT_SUPPORTED",
                    "operation is not registered",
                );
            };
            let input = ResourceRequest {
                request_id: request.request_id.clone(),
                provider_id: request.provider_id.clone(),
                operation: request.operation.clone(),
                payload,
            };
            return match operation(input) {
                Ok(result) => resource_response(&request.request_id, result),
                Err(error) => error_response(&request.request_id, &error.code, &error.message),
            };
        }

        let (role, operation_name) = split_relationship_operation(&request.operation);
        if let Some(handler) = self.plugin.get_relationship_handler(&request.resource) {
            if role.is_empty() {
                return error_response(
                    &request.request_id,
                    "NOT_SUPPORTED",
                    "relationship operation must include a role",
                );
            }
            if handler.role != role {
                return error_response(
                    &request.request_id,
                    "ROLE_MISMATCH",
                    "relationship role is not implemented by this plugin",
                );
            }
            let Some(operation) = handler.operations.get(operation_name) else {
                return error_response(
                    &request.request_id,
                    "NOT_SUPPORTED",
                    "relationship operation is not registered",
                );
            };
            let input = RelationshipRequest {
                request_id: request.request_id.clone(),
                provider_id: request.provider_id.clone(),
                source_id: request
                    .metadata
                    .get("source_resource_id")
                    .cloned()
                    .unwrap_or_default(),
                target_id: request
                    .metadata
                    .get("target_resource_id")
                    .cloned()
                    .unwrap_or_default(),
                operation: operation_name.to_string(),
                payload,
            };
            return match operation(input) {
                Ok(result) => relationship_response(&request.request_id, result),
                Err(error) => error_response(&request.request_id, &error.code, &error.message),
            };
        }

        error_response(&request.request_id, "NOT_FOUND", "plugin handler not found")
    }
}

#[tonic::async_trait]
impl PluginExecutor for ExecutorService {
    async fn invoke(
        &self,
        request: Request<pb::InvokeRequest>,
    ) -> Result<Response<pb::InvokeResponse>, Status> {
        Ok(Response::new(self.invoke_inner(request.into_inner()).await))
    }

    async fn invoke_async(
        &self,
        request: Request<pb::InvokeRequest>,
    ) -> Result<Response<pb::OperationStatus>, Status> {
        let request = request.into_inner();
        let operation_id = if request.idempotency_key.is_empty() {
            if request.request_id.is_empty() {
                format!("operation-{}", uuid_like_id())
            } else {
                request.request_id.clone()
            }
        } else {
            request.idempotency_key.clone()
        };

        let mut operations = self.operations.lock().await;
        if let Some(existing) = operations.get(&operation_id) {
            return Ok(Response::new(existing.clone()));
        }
        let status = pb::OperationStatus {
            operation_id: operation_id.clone(),
            state: pb::OperationState::Running as i32,
            resource: request.resource.clone(),
            resource_version: request.resource_version.clone(),
            operation_name: request.operation.clone(),
            started_at: Some(now()),
            updated_at: Some(now()),
            ..Default::default()
        };
        operations.insert(operation_id.clone(), status.clone());
        drop(operations);

        let cancellation = Arc::new(AtomicBool::new(false));
        self.cancellations
            .lock()
            .await
            .insert(operation_id.clone(), cancellation.clone());
        let service = self.clone();
        tokio::spawn(async move {
            let response = service.invoke_inner(request).await;
            let mut operations = service.operations.lock().await;
            if let Some(status) = operations.get_mut(&operation_id) {
                status.updated_at = Some(now());
                status.completed_at = status.updated_at;
                status.progress_percent = 100;
                if cancellation.load(Ordering::Relaxed)
                    || status.state == pb::OperationState::Cancelling as i32
                {
                    status.state = pb::OperationState::Cancelled as i32;
                    status.error = Some(proto_error("CANCELLED", "operation cancelled"));
                } else if response.success {
                    status.state = pb::OperationState::Succeeded as i32;
                    status.result = response.result;
                } else {
                    status.state = pb::OperationState::Failed as i32;
                    status.error = response.error;
                }
            }
            service.cancellations.lock().await.remove(&operation_id);
        });

        Ok(Response::new(status))
    }

    async fn get_operation_status(
        &self,
        request: Request<pb::GetOperationStatusRequest>,
    ) -> Result<Response<pb::OperationStatus>, Status> {
        let id = request.into_inner().operation_id;
        let operations = self.operations.lock().await;
        Ok(Response::new(operations.get(&id).cloned().unwrap_or_else(
            || pb::OperationStatus {
                operation_id: id,
                error: Some(proto_error("NOT_FOUND", "operation not found")),
                ..Default::default()
            },
        )))
    }

    async fn cancel_operation(
        &self,
        request: Request<pb::CancelOperationRequest>,
    ) -> Result<Response<pb::OperationStatus>, Status> {
        let id = request.into_inner().operation_id;
        let mut operations = self.operations.lock().await;
        let Some(status) = operations.get_mut(&id) else {
            return Ok(Response::new(pb::OperationStatus {
                operation_id: id,
                error: Some(proto_error("NOT_FOUND", "operation not found")),
                ..Default::default()
            }));
        };
        if status.state == pb::OperationState::Pending as i32
            || status.state == pb::OperationState::Running as i32
        {
            status.state = pb::OperationState::Cancelling as i32;
            status.updated_at = Some(now());
            if let Some(token) = self.cancellations.lock().await.get(&id) {
                token.store(true, Ordering::Relaxed);
            }
        }
        Ok(Response::new(status.clone()))
    }

    async fn reconcile(
        &self,
        _request: Request<pb::ReconcileRequest>,
    ) -> Result<Response<pb::ReconcileResponse>, Status> {
        Ok(Response::new(pb::ReconcileResponse {
            success: false,
            error: Some(proto_error(
                "NOT_SUPPORTED",
                "reconcile is owned by Orion core",
            )),
            ..Default::default()
        }))
    }

    async fn health_check(
        &self,
        _request: Request<pb::HealthCheckRequest>,
    ) -> Result<Response<pb::HealthCheckResponse>, Status> {
        Ok(Response::new(pb::HealthCheckResponse {
            healthy: true,
            message: "ok".to_string(),
        }))
    }
}

fn split_relationship_operation(operation: &str) -> (&str, &str) {
    operation.split_once(':').unwrap_or(("", operation))
}

fn uuid_like_id() -> u128 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_nanos()
}

fn now() -> prost_types::Timestamp {
    prost_types::Timestamp::from(std::time::SystemTime::now())
}

fn proto_error(code: &str, message: &str) -> ProtoError {
    ProtoError {
        code: code.to_string(),
        message: message.to_string(),
        ..Default::default()
    }
}

fn error_response(request_id: &str, code: &str, message: &str) -> pb::InvokeResponse {
    pb::InvokeResponse {
        request_id: request_id.to_string(),
        success: false,
        error: Some(proto_error(code, message)),
        ..Default::default()
    }
}

fn resource_response(request_id: &str, response: crate::ResourceResponse) -> pb::InvokeResponse {
    let mut result = pb::InvokeResponse {
        request_id: request_id.to_string(),
        success: response.success,
        ..Default::default()
    };
    result.result = response
        .result
        .as_deref()
        .map(json_to_struct)
        .transpose()
        .unwrap_or_default();
    result.error = response
        .error
        .map(|error| proto_error(&error.code, &error.message));
    result
}

fn relationship_response(
    request_id: &str,
    response: crate::RelationshipResponse,
) -> pb::InvokeResponse {
    let mut result = pb::InvokeResponse {
        request_id: request_id.to_string(),
        success: response.success,
        ..Default::default()
    };
    result.result = response
        .result
        .as_deref()
        .map(json_to_struct)
        .transpose()
        .unwrap_or_default();
    result.error = response
        .error
        .map(|error| proto_error(&error.code, &error.message));
    result
}

fn struct_to_json_bytes(value: Option<&Struct>) -> Vec<u8> {
    let json = value
        .map(struct_to_json)
        .unwrap_or(JsonValue::Object(Map::new()));
    serde_json::to_vec(&json).unwrap_or_else(|_| b"{}".to_vec())
}

fn struct_to_json(value: &Struct) -> JsonValue {
    let mut object = Map::new();
    for (key, value) in &value.fields {
        object.insert(key.clone(), value_to_json(value));
    }
    JsonValue::Object(object)
}

fn value_to_json(value: &Value) -> JsonValue {
    match &value.kind {
        Some(Kind::NullValue(_)) | None => JsonValue::Null,
        Some(Kind::NumberValue(value)) => {
            if value.is_finite()
                && value.fract() == 0.0
                && *value >= i64::MIN as f64
                && *value <= i64::MAX as f64
            {
                JsonValue::Number(Number::from(*value as i64))
            } else {
                Number::from_f64(*value)
                    .map(JsonValue::Number)
                    .unwrap_or(JsonValue::Null)
            }
        }
        Some(Kind::StringValue(value)) => JsonValue::String(value.clone()),
        Some(Kind::BoolValue(value)) => JsonValue::Bool(*value),
        Some(Kind::StructValue(value)) => struct_to_json(value),
        Some(Kind::ListValue(ListValue { values })) => {
            JsonValue::Array(values.iter().map(value_to_json).collect())
        }
    }
}

fn json_to_struct(bytes: &[u8]) -> Result<Struct, serde_json::Error> {
    let value: JsonValue = serde_json::from_slice(bytes)?;
    Ok(match value {
        JsonValue::Object(object) => Struct {
            fields: object
                .into_iter()
                .map(|(key, value)| (key, json_to_value(value)))
                .collect(),
        },
        value => Struct {
            fields: BTreeMap::from([(String::from("value"), json_to_value(value))]),
        },
    })
}

fn json_to_value(value: JsonValue) -> Value {
    let kind = match value {
        JsonValue::Null => Kind::NullValue(0),
        JsonValue::Bool(value) => Kind::BoolValue(value),
        JsonValue::Number(value) => Kind::NumberValue(value.as_f64().unwrap_or_default()),
        JsonValue::String(value) => Kind::StringValue(value),
        JsonValue::Array(values) => Kind::ListValue(ListValue {
            values: values.into_iter().map(json_to_value).collect(),
        }),
        JsonValue::Object(values) => Kind::StructValue(Struct {
            fields: values
                .into_iter()
                .map(|(key, value)| (key, json_to_value(value)))
                .collect(),
        }),
    };
    Value { kind: Some(kind) }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{Config, OrionError, Plugin, RelationshipResponse, ResourceResponse};
    use serde_json::json;
    use std::sync::atomic::{AtomicBool, AtomicUsize};
    use std::time::{Duration, SystemTime, UNIX_EPOCH};

    fn config() -> Config {
        Config {
            id: "orion.io/test-plugin".to_string(),
            name: "Test Plugin".to_string(),
            version: "0.0.1".to_string(),
            vendor: "Orion".to_string(),
        }
    }

    fn base_plugin() -> Plugin {
        let plugin = Plugin::new(config());
        plugin
            .resource("orion.io/test", "v1")
            .handle(
                "echo",
                Box::new(|request: crate::ResourceRequest| {
                    let payload: JsonValue = request
                        .payload_json()
                        .map_err(|error| OrionError::new("INVALID_INPUT", error.to_string()))?;
                    Ok(ResourceResponse::success(json!({
                        "request_id": request.request_id,
                        "provider_id": request.provider_id,
                        "operation": request.operation,
                        "payload": payload,
                    })))
                }),
            )
            .handle(
                "fail",
                Box::new(|_request: crate::ResourceRequest| {
                    Err(OrionError::new("BOOM", "handler failed"))
                }),
            )
            .register();
        plugin
            .relationship("orion.io/attachment", "target")
            .handle(
                "attach",
                Box::new(|request: crate::RelationshipRequest| {
                    Ok(RelationshipResponse {
                        success: true,
                        result: Some(
                            serde_json::to_vec(&json!({
                                "source_id": request.source_id,
                                "target_id": request.target_id,
                                "operation": request.operation,
                                "payload": request.payload_json::<JsonValue>().unwrap_or(JsonValue::Null),
                            }))
                            .unwrap(),
                        ),
                        error: None,
                    })
                }),
            )
            .handle(
                "detach",
                Box::new(|_request: crate::RelationshipRequest| {
                    Err(OrionError::new("DETACH_FAILED", "detach is not possible"))
                }),
            )
            .register();
        plugin
    }

    fn json_struct(value: JsonValue) -> Struct {
        json_to_struct(&serde_json::to_vec(&value).unwrap()).unwrap()
    }

    fn request(resource: &str, operation: &str) -> pb::InvokeRequest {
        pb::InvokeRequest {
            request_id: "req-1".to_string(),
            provider_id: "provider-1".to_string(),
            resource: resource.to_string(),
            resource_version: "v1".to_string(),
            operation: operation.to_string(),
            ..Default::default()
        }
    }

    fn state(status: &pb::OperationStatus) -> pb::OperationState {
        pb::OperationState::try_from(status.state).unwrap()
    }

    async fn wait_for_terminal(service: &ExecutorService, id: &str) -> pb::OperationStatus {
        for _ in 0..300 {
            let status = service
                .get_operation_status(Request::new(pb::GetOperationStatusRequest {
                    operation_id: id.to_string(),
                }))
                .await
                .unwrap()
                .into_inner();
            if matches!(
                state(&status),
                pb::OperationState::Succeeded
                    | pb::OperationState::Failed
                    | pb::OperationState::Cancelled
            ) {
                wait_for_cleanup(service, id).await;
                return status;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        panic!("operation {id} did not reach a terminal state");
    }

    async fn wait_for_cleanup(service: &ExecutorService, id: &str) {
        for _ in 0..300 {
            if !service.cancellations.lock().await.contains_key(id) {
                return;
            }
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        panic!("operation {id} was not cleaned up");
    }

    #[test]
    fn normalize_address_handles_wildcards_and_errors() {
        assert_eq!(normalize_address(":50052").unwrap(), "[::]:50052");
        assert_eq!(
            normalize_address("127.0.0.1:50052").unwrap(),
            "127.0.0.1:50052"
        );

        let error = normalize_address("").unwrap_err();
        assert!(error.to_string().contains("cannot be empty"), "{error}");
    }

    #[test]
    fn split_relationship_operation_separates_role() {
        assert_eq!(
            split_relationship_operation("target:attach"),
            ("target", "attach")
        );
        assert_eq!(split_relationship_operation("attach"), ("", "attach"));
        assert_eq!(split_relationship_operation(""), ("", ""));
    }

    #[test]
    fn value_to_json_covers_every_protobuf_kind() {
        assert_eq!(value_to_json(&Value { kind: None }), JsonValue::Null);
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::NullValue(0))
            }),
            JsonValue::Null
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::NumberValue(42.0))
            }),
            json!(42)
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::NumberValue(1.5))
            }),
            json!(1.5)
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::NumberValue(f64::NAN))
            }),
            JsonValue::Null
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::StringValue("text".to_string()))
            }),
            json!("text")
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::BoolValue(true))
            }),
            json!(true)
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::ListValue(ListValue {
                    values: vec![
                        Value {
                            kind: Some(Kind::StringValue("a".to_string()))
                        },
                        Value {
                            kind: Some(Kind::BoolValue(false))
                        },
                    ],
                }))
            }),
            json!(["a", false])
        );
        assert_eq!(
            value_to_json(&Value {
                kind: Some(Kind::StructValue(Struct {
                    fields: BTreeMap::from([(
                        "nested".to_string(),
                        Value {
                            kind: Some(Kind::NullValue(0))
                        },
                    )]),
                }))
            }),
            json!({"nested": null})
        );
    }

    #[test]
    fn json_to_value_covers_every_json_kind() {
        for value in [
            JsonValue::Null,
            json!(true),
            json!(7),
            json!(1.25),
            json!("text"),
            json!([1, "two"]),
            json!({"three": null}),
        ] {
            let converted = json_to_value(value.clone());
            assert!(converted.kind.is_some());
            assert_eq!(value_to_json(&converted), value);
        }
    }

    #[test]
    fn struct_to_json_bytes_defaults_to_empty_object() {
        assert_eq!(struct_to_json_bytes(None), b"{}".to_vec());

        let bytes = struct_to_json_bytes(Some(&json_struct(json!({"size": 10, "pool": "tank"}))));
        let decoded: JsonValue = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(decoded, json!({"size": 10, "pool": "tank"}));
    }

    #[test]
    fn json_to_struct_wraps_scalars_and_arrays() {
        let object = json_to_struct(br#"{"name":"vol"}"#).unwrap();
        let decoded = value_to_json(&Value {
            kind: Some(Kind::StructValue(object)),
        });
        assert_eq!(decoded, json!({"name": "vol"}));

        let scalar = json_to_struct(b"\"plain\"").unwrap();
        assert!(scalar.fields.contains_key("value"));

        let array = json_to_struct(b"[1,2]").unwrap();
        assert!(array.fields.contains_key("value"));

        let error = json_to_struct(b"not-json").unwrap_err();
        assert!(error.is_syntax() || error.is_eof(), "{error}");
    }

    #[test]
    fn json_struct_roundtrip_preserves_nested_values() {
        let original = json!({
            "name": "vol",
            "size": 10,
            "ratio": 0.5,
            "enabled": true,
            "labels": {"tier": "fast"},
            "items": [1, {"nested": null}],
        });
        let encoded = serde_json::to_vec(&original).unwrap();
        let structure = json_to_struct(&encoded).unwrap();
        let decoded = value_to_json(&Value {
            kind: Some(Kind::StructValue(structure)),
        });
        assert_eq!(decoded, original);
    }

    #[test]
    fn proto_error_and_error_response_keep_code_and_message() {
        let error = proto_error("INVALID_INPUT", "payload is invalid");
        assert_eq!(error.code, "INVALID_INPUT");
        assert_eq!(error.message, "payload is invalid");

        let response = error_response("req-9", "NOT_FOUND", "handler missing");
        assert_eq!(response.request_id, "req-9");
        assert!(!response.success);
        assert!(response.result.is_none());
        let error = response.error.unwrap();
        assert_eq!(error.code, "NOT_FOUND");
        assert_eq!(error.message, "handler missing");
    }

    #[test]
    fn resource_response_maps_result_and_error() {
        let success = resource_response("req-1", ResourceResponse::success(json!({"id": "vol-1"})));
        assert!(success.success);
        assert_eq!(success.request_id, "req-1");
        let result = value_to_json(&Value {
            kind: Some(Kind::StructValue(success.result.unwrap())),
        });
        assert_eq!(result["id"], json!("vol-1"));
        assert!(success.error.is_none());

        let failure = resource_response(
            "req-2",
            ResourceResponse::error("RESOURCE_BUSY", "volume is locked"),
        );
        assert!(!failure.success);
        assert!(failure.result.is_none());
        assert_eq!(failure.error.unwrap().code, "RESOURCE_BUSY");

        let invalid = resource_response(
            "req-3",
            ResourceResponse {
                success: true,
                result: Some(b"not-json".to_vec()),
                error: None,
            },
        );
        assert!(invalid.success);
        assert!(invalid.result.is_none());
    }

    #[test]
    fn relationship_response_maps_result_and_error() {
        let success = relationship_response(
            "req-1",
            RelationshipResponse {
                success: true,
                result: Some(serde_json::to_vec(&json!({"attached": true})).unwrap()),
                error: None,
            },
        );
        assert!(success.success);
        let result = value_to_json(&Value {
            kind: Some(Kind::StructValue(success.result.unwrap())),
        });
        assert_eq!(result["attached"], json!(true));

        let failure = relationship_response(
            "req-2",
            RelationshipResponse {
                success: false,
                result: None,
                error: Some(OrionError::new("ROLE_MISMATCH", "role is not implemented")),
            },
        );
        assert!(!failure.success);
        let error = failure.error.unwrap();
        assert_eq!(error.code, "ROLE_MISMATCH");
    }

    #[test]
    fn generated_helpers_produce_usable_values() {
        assert!(uuid_like_id() > 0);

        let timestamp = now();
        let seconds = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_secs() as i64;
        assert!(timestamp.seconds <= seconds);
        assert!(timestamp.seconds > 1_600_000_000);
    }

    #[tokio::test]
    async fn invoke_returns_not_found_for_unknown_handlers() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .invoke(Request::new(request("orion.io/missing", "create")))
            .await
            .unwrap()
            .into_inner();
        assert!(!response.success);
        assert_eq!(response.error.unwrap().code, "NOT_FOUND");
    }

    #[tokio::test]
    async fn invoke_returns_not_supported_for_unknown_operation() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .invoke_inner(request("orion.io/test", "resize"))
            .await;
        assert!(!response.success);
        let error = response.error.unwrap();
        assert_eq!(error.code, "NOT_SUPPORTED");
        assert_eq!(error.message, "operation is not registered");
    }

    #[tokio::test]
    async fn invoke_passes_decoded_payload_to_resource_handler() {
        let service = ExecutorService::new(base_plugin());
        let mut invoke = request("orion.io/test", "echo");
        invoke.payload = Some(json_struct(json!({"size": 10, "pool": "tank"})));

        let response = service.invoke_inner(invoke).await;
        assert!(response.success);
        assert_eq!(response.request_id, "req-1");
        let result = value_to_json(&Value {
            kind: Some(Kind::StructValue(response.result.unwrap())),
        });
        assert_eq!(result["request_id"], json!("req-1"));
        assert_eq!(result["provider_id"], json!("provider-1"));
        assert_eq!(result["operation"], json!("echo"));
        assert_eq!(result["payload"], json!({"size": 10, "pool": "tank"}));
    }

    #[tokio::test]
    async fn invoke_maps_handler_errors_to_protocol_errors() {
        let service = ExecutorService::new(base_plugin());
        let response = service.invoke_inner(request("orion.io/test", "fail")).await;
        assert!(!response.success);
        let error = response.error.unwrap();
        assert_eq!(error.code, "BOOM");
        assert_eq!(error.message, "handler failed");
        assert!(response.result.is_none());
    }

    #[tokio::test]
    async fn invoke_relationship_requires_role_and_match() {
        let service = ExecutorService::new(base_plugin());

        let missing_role = service
            .invoke_inner(request("orion.io/attachment", "attach"))
            .await;
        let error = missing_role.error.unwrap();
        assert_eq!(error.code, "NOT_SUPPORTED");
        assert_eq!(error.message, "relationship operation must include a role");

        let wrong_role = service
            .invoke_inner(request("orion.io/attachment", "source:attach"))
            .await;
        let error = wrong_role.error.unwrap();
        assert_eq!(error.code, "ROLE_MISMATCH");
        assert_eq!(
            error.message,
            "relationship role is not implemented by this plugin"
        );
    }

    #[tokio::test]
    async fn invoke_relationship_rejects_unregistered_operation() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .invoke_inner(request("orion.io/attachment", "target:resize"))
            .await;
        let error = response.error.unwrap();
        assert_eq!(error.code, "NOT_SUPPORTED");
        assert_eq!(error.message, "relationship operation is not registered");
    }

    #[tokio::test]
    async fn invoke_relationship_maps_metadata_to_request_ids() {
        let service = ExecutorService::new(base_plugin());
        let mut invoke = request("orion.io/attachment", "target:attach");
        invoke
            .metadata
            .insert("source_resource_id".to_string(), "source-1".to_string());
        invoke
            .metadata
            .insert("target_resource_id".to_string(), "target-1".to_string());
        invoke.payload = Some(json_struct(json!({"mode": "rw"})));

        let response = service.invoke_inner(invoke).await;
        assert!(response.success);
        let result = value_to_json(&Value {
            kind: Some(Kind::StructValue(response.result.unwrap())),
        });
        assert_eq!(result["source_id"], json!("source-1"));
        assert_eq!(result["target_id"], json!("target-1"));
        assert_eq!(result["operation"], json!("attach"));
        assert_eq!(result["payload"], json!({"mode": "rw"}));
    }

    #[tokio::test]
    async fn invoke_relationship_maps_handler_errors() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .invoke_inner(request("orion.io/attachment", "target:detach"))
            .await;
        assert!(!response.success);
        let error = response.error.unwrap();
        assert_eq!(error.code, "DETACH_FAILED");
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn invoke_async_completes_with_result() {
        let service = ExecutorService::new(base_plugin());
        let mut invoke = request("orion.io/test", "echo");
        invoke.idempotency_key = "idem-1".to_string();
        invoke.payload = Some(json_struct(json!({"size": 2})));

        let initial = service
            .invoke_async(Request::new(invoke))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(initial.operation_id, "idem-1");
        assert_eq!(state(&initial), pb::OperationState::Running);
        assert_eq!(initial.resource, "orion.io/test");
        assert_eq!(initial.resource_version, "v1");
        assert_eq!(initial.operation_name, "echo");
        assert!(initial.started_at.is_some());

        let completed = wait_for_terminal(&service, "idem-1").await;
        assert_eq!(state(&completed), pb::OperationState::Succeeded);
        assert_eq!(completed.progress_percent, 100);
        assert!(completed.completed_at.is_some());
        assert!(completed.error.is_none());
        let result = value_to_json(&Value {
            kind: Some(Kind::StructValue(completed.result.unwrap())),
        });
        assert_eq!(result["payload"], json!({"size": 2}));
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn invoke_async_marks_failures() {
        let service = ExecutorService::new(base_plugin());
        let mut invoke = request("orion.io/test", "fail");
        invoke.idempotency_key = "idem-fail".to_string();

        service.invoke_async(Request::new(invoke)).await.unwrap();

        let completed = wait_for_terminal(&service, "idem-fail").await;
        assert_eq!(state(&completed), pb::OperationState::Failed);
        assert_eq!(completed.error.unwrap().code, "BOOM");
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn invoke_async_reuses_idempotency_key() {
        let calls = Arc::new(AtomicUsize::new(0));
        let counted = calls.clone();
        let plugin = base_plugin();
        plugin
            .resource("orion.io/counted", "v1")
            .handle(
                "run",
                Box::new(move |_request: crate::ResourceRequest| {
                    counted.fetch_add(1, Ordering::SeqCst);
                    Ok(ResourceResponse::success(json!({"ok": true})))
                }),
            )
            .register();
        let service = ExecutorService::new(plugin);

        let mut first = request("orion.io/counted", "run");
        first.idempotency_key = "idem-shared".to_string();
        service
            .invoke_async(Request::new(first.clone()))
            .await
            .unwrap();
        wait_for_terminal(&service, "idem-shared").await;

        let second = service
            .invoke_async(Request::new(first))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(second.operation_id, "idem-shared");
        assert_eq!(state(&second), pb::OperationState::Succeeded);
        assert_eq!(calls.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn invoke_async_derives_operation_ids() {
        let service = ExecutorService::new(base_plugin());

        let from_request = service
            .invoke_async(Request::new(request("orion.io/test", "echo")))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(from_request.operation_id, "req-1");

        let generated = service
            .invoke_async(Request::new(pb::InvokeRequest {
                resource: "orion.io/test".to_string(),
                operation: "echo".to_string(),
                ..Default::default()
            }))
            .await
            .unwrap()
            .into_inner();
        assert!(generated.operation_id.starts_with("operation-"));
    }

    #[tokio::test]
    async fn get_operation_status_reports_missing_operations() {
        let service = ExecutorService::new(base_plugin());
        let status = service
            .get_operation_status(Request::new(pb::GetOperationStatusRequest {
                operation_id: "missing".to_string(),
            }))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(status.operation_id, "missing");
        assert_eq!(status.error.unwrap().code, "NOT_FOUND");
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn cancel_operation_stops_running_operation() {
        let started = Arc::new(AtomicBool::new(false));
        let started_flag = started.clone();
        let plugin = base_plugin();
        plugin
            .resource("orion.io/slow", "v1")
            .handle(
                "run",
                Box::new(move |_request: crate::ResourceRequest| {
                    started_flag.store(true, Ordering::SeqCst);
                    std::thread::sleep(Duration::from_millis(500));
                    Ok(ResourceResponse::success(json!({"done": true})))
                }),
            )
            .register();
        let service = ExecutorService::new(plugin);

        let mut invoke = request("orion.io/slow", "run");
        invoke.idempotency_key = "idem-slow".to_string();
        service.invoke_async(Request::new(invoke)).await.unwrap();

        for _ in 0..200 {
            if started.load(Ordering::SeqCst) {
                break;
            }
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
        assert!(started.load(Ordering::SeqCst), "handler never started");

        let cancelling = service
            .cancel_operation(Request::new(pb::CancelOperationRequest {
                operation_id: "idem-slow".to_string(),
                context: None,
            }))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(state(&cancelling), pb::OperationState::Cancelling);

        let completed = wait_for_terminal(&service, "idem-slow").await;
        assert_eq!(state(&completed), pb::OperationState::Cancelled);
        assert_eq!(completed.error.unwrap().code, "CANCELLED");
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn cancel_operation_ignores_completed_operations() {
        let service = ExecutorService::new(base_plugin());
        let mut invoke = request("orion.io/test", "echo");
        invoke.idempotency_key = "idem-done".to_string();
        service.invoke_async(Request::new(invoke)).await.unwrap();
        wait_for_terminal(&service, "idem-done").await;

        let status = service
            .cancel_operation(Request::new(pb::CancelOperationRequest {
                operation_id: "idem-done".to_string(),
                context: None,
            }))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(state(&status), pb::OperationState::Succeeded);
        assert!(status.error.is_none());
    }

    #[tokio::test]
    async fn cancel_operation_reports_missing_operations() {
        let service = ExecutorService::new(base_plugin());
        let status = service
            .cancel_operation(Request::new(pb::CancelOperationRequest {
                operation_id: "missing".to_string(),
                context: None,
            }))
            .await
            .unwrap()
            .into_inner();
        assert_eq!(status.operation_id, "missing");
        assert_eq!(status.error.unwrap().code, "NOT_FOUND");
    }

    #[tokio::test]
    async fn reconcile_is_owned_by_orion_core() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .reconcile(Request::new(pb::ReconcileRequest::default()))
            .await
            .unwrap()
            .into_inner();
        assert!(!response.success);
        let error = response.error.unwrap();
        assert_eq!(error.code, "NOT_SUPPORTED");
        assert_eq!(error.message, "reconcile is owned by Orion core");
    }

    #[tokio::test]
    async fn health_check_reports_healthy() {
        let service = ExecutorService::new(base_plugin());
        let response = service
            .health_check(Request::new(pb::HealthCheckRequest::default()))
            .await
            .unwrap()
            .into_inner();
        assert!(response.healthy);
        assert_eq!(response.message, "ok");
    }

    #[tokio::test]
    async fn serve_rejects_invalid_addresses() {
        let empty = crate::serve(base_plugin(), "").await;
        assert!(empty.is_err());
        assert!(empty.unwrap_err().to_string().contains("cannot be empty"));

        let malformed = crate::serve(base_plugin(), "not-an-address").await;
        assert!(malformed.is_err());
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn grpc_server_serves_health_and_invoke_over_loopback() {
        let port = std::net::TcpListener::bind("127.0.0.1:0")
            .unwrap()
            .local_addr()
            .unwrap()
            .port();
        let address = format!("127.0.0.1:{port}");
        let server = tokio::spawn(crate::serve(base_plugin(), address.clone()));

        let endpoint = format!("http://{address}");
        let mut client = None;
        for _ in 0..100 {
            match pb::plugin_executor_client::PluginExecutorClient::connect(endpoint.clone()).await
            {
                Ok(value) => {
                    client = Some(value);
                    break;
                }
                Err(_) => tokio::time::sleep(Duration::from_millis(50)).await,
            }
        }
        let mut client = client.expect("plugin server did not start listening");

        let health = client
            .health_check(pb::HealthCheckRequest::default())
            .await
            .unwrap()
            .into_inner();
        assert!(health.healthy);
        assert_eq!(health.message, "ok");

        let response = client
            .invoke(request("orion.io/test", "echo"))
            .await
            .unwrap()
            .into_inner();
        assert!(response.success);
        assert_eq!(response.request_id, "req-1");

        let relationship = client
            .invoke(request("orion.io/attachment", "target:attach"))
            .await
            .unwrap()
            .into_inner();
        assert!(relationship.success);

        server.abort();
    }
}
