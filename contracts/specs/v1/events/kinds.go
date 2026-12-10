package events

const (
	ResourceCreatedKind     = "orion.io/resource.created"
	ResourceUpdatedKind     = "orion.io/resource.updated"
	ResourceDeletedKind     = "orion.io/resource.deleted"
	UsageRecordedKind       = "orion.io/usage.recorded"
	OperationCompletedKind  = "orion.io/operation.completed"
	ProviderUnavailableKind = "orion.io/provider.unavailable"
	QuotaExceededKind       = "orion.io/quota.exceeded"
	SecretRotatedKind       = "orion.io/secret.rotated"
)
