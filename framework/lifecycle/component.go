package lifecycle

import "context"

// Component owns cleanup of resources acquired during a failed Start. Stop must
// honor its deadline, including when the parent runtime context is canceled.
type Component interface {
	Name() string
	Start(context.Context) error
	Stop(context.Context) error
}
