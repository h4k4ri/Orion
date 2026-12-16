package driver

import (
	"strings"
	"testing"
)

func TestNewDriverContainerd(t *testing.T) {
	d, err := NewDriver("containerd", Config{Address: "/run/containerd.sock"})
	if err != nil {
		t.Fatalf("NewDriver: %v", err)
	}
	containerdDriver, ok := d.(*ContainerdDriver)
	if !ok {
		t.Fatalf("driver type = %T, want *ContainerdDriver", d)
	}
	if containerdDriver.address != "/run/containerd.sock" {
		t.Fatalf("address = %q, want configured address", containerdDriver.address)
	}
}

func TestNewDriverKubernetesAliases(t *testing.T) {
	t.Setenv("KUBECONFIG", writeKubeconfig(t))
	t.Setenv("KUBERNETES_NAMESPACE", "")

	for _, backend := range []string{"kubernetes", "k8s"} {
		d, err := NewDriver(backend, Config{})
		if err != nil {
			t.Fatalf("NewDriver(%q): %v", backend, err)
		}
		kubernetesDriver, ok := d.(*KubernetesDriver)
		if !ok {
			t.Fatalf("NewDriver(%q) type = %T, want *KubernetesDriver", backend, d)
		}
		if kubernetesDriver.namespace != "default" {
			t.Fatalf("NewDriver(%q) namespace = %q, want default", backend, kubernetesDriver.namespace)
		}
	}
}

func TestNewDriverUnsupportedBackend(t *testing.T) {
	_, err := NewDriver("docker", Config{})
	if err == nil || !strings.Contains(err.Error(), "unsupported backend: docker") {
		t.Fatalf("error = %v, want unsupported backend", err)
	}
}
