// Package workertest provides a configurable fake worker.Resolver for tests.
package workertest

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/project-ai-services/ai-services/internal/pkg/catalog/apiserver/services/worker"
	"github.com/project-ai-services/ai-services/internal/pkg/runtime"
)

var _ worker.Resolver = (*Resolver)(nil)

// Resolver is a fake worker.Resolver. It works in one of two modes:
//   - single worker: every call answers with Runtime, RType and Name.
//   - several workers: when Runtimes is set, the runtime and its type are looked up by worker name,
//     and Names maps a worker database ID to its name.
//
// A non-nil Err makes every lookup that can fail return it.
type Resolver struct {
	Runtime runtime.Runtime
	RType   string
	Name    string
	Err     error
	// IDFound is what ID reports for any worker name.
	IDFound bool

	Names    map[uuid.UUID]string
	Runtimes map[string]runtime.Runtime
	// Namespaces records the namespace each worker's runtime was requested with, when not nil.
	Namespaces map[string]string
}

func (r *Resolver) runtimeType(name string) string {
	if rt, ok := r.Runtimes[name]; ok {
		return string(rt.Type())
	}

	return r.RType
}

// ID implements worker.Resolver.
func (r *Resolver) ID(_ string) (uuid.UUID, bool) { return uuid.New(), r.IDFound }

// Info implements worker.Resolver.
func (r *Resolver) Info(_ context.Context, id uuid.UUID) (string, string, error) {
	if r.Err != nil {
		return "", "", r.Err
	}

	if r.Runtimes == nil {
		return r.Name, r.RType, nil
	}

	name, ok := r.Names[id]
	if !ok {
		return "", "", fmt.Errorf("unknown worker %s", id)
	}

	return name, r.runtimeType(name), nil
}

// Validate implements worker.Resolver.
func (r *Resolver) Validate(_ context.Context, _ string) error { return r.Err }

// RuntimeType implements worker.Resolver.
func (r *Resolver) RuntimeType(_ context.Context, name string) (string, error) {
	return r.runtimeType(name), r.Err
}

// DomainSuffix implements worker.Resolver.
func (r *Resolver) DomainSuffix(_ string) (string, error) { return ".nip.io", r.Err }

// PrivateIngressHost implements worker.Resolver.
func (r *Resolver) PrivateIngressHost(name string) (string, error) {
	return name + ".nip.io", r.Err
}

// PrivateIngressPort implements worker.Resolver.
func (r *Resolver) PrivateIngressPort(_ string) string { return "8080" }

// NewRuntime implements worker.Resolver.
func (r *Resolver) NewRuntime(_ context.Context, name, namespace string) (runtime.Runtime, error) {
	if r.Err != nil {
		return nil, r.Err
	}

	if r.Namespaces != nil {
		r.Namespaces[name] = namespace
	}

	if r.Runtimes != nil {
		return r.Runtimes[name], nil
	}

	return r.Runtime, nil
}
