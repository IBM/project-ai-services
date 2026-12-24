package helm

import (
	"context"
	"fmt"

	"helm.sh/helm/v4/pkg/cli"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1apply "k8s.io/client-go/applyconfigurations/core/v1"
	"k8s.io/client-go/kubernetes"
)

// namespaceFieldManager owns the labels EnsureNamespaceLabels sets.
// It must differ from Helm's default field manager (the binary name, "ai-services"),
// otherwise Helm's CreateNamespace apply would remove these labels.
const namespaceFieldManager = "ai-services-namespace-labels"

// EnsureNamespaceLabels creates the namespace when it does not exist and sets labels on it. It is
// idempotent. A server-side apply owns only the labels given, so the namespace's other labels are
// kept. Helm's CreateNamespace cannot set labels, so the labels are applied before Helm installs
// into the namespace, which Helm then finds already present.
func EnsureNamespaceLabels(ctx context.Context, namespace string, labels map[string]string) error {
	cfg, err := cli.New().RESTClientGetter().ToRESTConfig()
	if err != nil {
		return fmt.Errorf("helm: load cluster config to label namespace %q: %w", namespace, err)
	}

	clientset, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("helm: create client to label namespace %q: %w", namespace, err)
	}

	_, err = clientset.CoreV1().Namespaces().Apply(ctx,
		corev1apply.Namespace(namespace).WithLabels(labels),
		metav1.ApplyOptions{FieldManager: namespaceFieldManager, Force: true})
	if err != nil {
		return fmt.Errorf("helm: label namespace %q: %w", namespace, err)
	}

	return nil
}
