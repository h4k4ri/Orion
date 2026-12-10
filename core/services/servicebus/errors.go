package servicebus

import "errors"

// Typed service-bus errors. All of them work with errors.Is and support
// wrapping with %w so callers can add contract/caller context.
var (
	// ErrNoImplementation means no registered plugin provides the contract,
	// or every provider is currently unavailable.
	ErrNoImplementation = errors.New("servicebus: no implementation for contract")

	// ErrUnauthorized means the caller neither provides the contract, nor
	// declares it in requires, nor holds the "services.invoke" permission.
	ErrUnauthorized = errors.New("servicebus: caller is not authorized to invoke contract")

	// ErrUnmetDependency means the caller declares the contract's kind in
	// requires and no registered plugin satisfies that requirement.
	ErrUnmetDependency = errors.New("servicebus: caller dependency is unmet")

	// ErrInvalidContract means the requested kind/version/method is malformed.
	ErrInvalidContract = errors.New("servicebus: invalid contract")
)
