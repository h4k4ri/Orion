package driver

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/horizon/orion/plugins/containers/container"
)

func newFakeKubernetesDriver(t *testing.T, objects ...runtime.Object) (*KubernetesDriver, *k8sfake.Clientset) {
	t.Helper()
	client := k8sfake.NewSimpleClientset(objects...)
	return &KubernetesDriver{client: client, namespace: "default"}, client
}

func TestNewKubernetesDriver(t *testing.T) {
	t.Setenv("KUBECONFIG", writeKubeconfig(t))
	t.Setenv("KUBERNETES_NAMESPACE", "team-a")

	d, err := NewKubernetesDriver(Config{})
	if err != nil {
		t.Fatalf("NewKubernetesDriver: %v", err)
	}
	driver, ok := d.(*KubernetesDriver)
	if !ok {
		t.Fatalf("driver type = %T, want *KubernetesDriver", d)
	}
	if driver.namespace != "team-a" {
		t.Fatalf("namespace = %q, want team-a", driver.namespace)
	}
}

func TestNewKubernetesDriverDefaultNamespace(t *testing.T) {
	t.Setenv("KUBECONFIG", writeKubeconfig(t))
	t.Setenv("KUBERNETES_NAMESPACE", "")

	d, err := NewKubernetesDriver(Config{})
	if err != nil {
		t.Fatalf("NewKubernetesDriver: %v", err)
	}
	if d.(*KubernetesDriver).namespace != "default" {
		t.Fatalf("namespace = %q, want default", d.(*KubernetesDriver).namespace)
	}
}

func TestNewKubernetesDriverInvalidKubeconfig(t *testing.T) {
	t.Setenv("KUBECONFIG", "/nonexistent/kubeconfig")

	_, err := NewKubernetesDriver(Config{})
	if err == nil || !strings.Contains(err.Error(), "failed to build kubeconfig") {
		t.Fatalf("error = %v, want kubeconfig failure", err)
	}
}

func TestNewKubernetesDriverFallsBackToDefaultPath(t *testing.T) {
	t.Setenv("KUBECONFIG", "")

	d, err := NewKubernetesDriver(Config{})
	if err != nil {
		if !strings.Contains(err.Error(), "failed to build kubeconfig") {
			t.Fatalf("error = %v, want kubeconfig failure or a usable driver", err)
		}
		return
	}
	if d == nil {
		t.Fatal("driver is nil without error")
	}
}

func TestKubernetesListContainers(t *testing.T) {
	created := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "web",
			Namespace:         "default",
			UID:               "uid-1",
			Labels:            map[string]string{"app": "web"},
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{
			{
				Name:         "web",
				Image:        "nginx:1.27",
				RestartCount: 2,
				State:        corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			},
			{
				Name:  "sidecar",
				Image: "envoy:1",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}},
			},
		}},
	}
	d, _ := newFakeKubernetesDriver(t, pod)

	containers, err := d.ListContainers(context.Background(), ListOptions{})
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if len(containers) != 2 {
		t.Fatalf("containers = %+v, want two entries", containers)
	}
	first := containers[0]
	if first.ID != "uid-1/web" || first.Name != "web" || first.Image != "nginx:1.27" {
		t.Fatalf("unexpected container: %+v", first)
	}
	if first.State != container.ContainerStateRunning || first.PodID != "uid-1" || first.NodeName != "node-a" {
		t.Fatalf("unexpected state: %+v", first)
	}
	if first.RestartCount != 2 || first.Labels["app"] != "web" || !first.CreatedAt.Equal(created) {
		t.Fatalf("unexpected metadata: %+v", first)
	}
	if containers[1].State != container.ContainerStateStopped {
		t.Fatalf("terminated container state = %q, want STOPPED", containers[1].State)
	}
}

func TestKubernetesListContainersNamespaceAndSelector(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	d.namespace = "team-a"

	var gotNamespace string
	client.PrependReactor("list", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		gotNamespace = action.(k8stesting.ListAction).GetNamespace()
		return true, &corev1.PodList{}, nil
	})

	if _, err := d.ListContainers(context.Background(), ListOptions{Labels: map[string]string{"app": "web"}}); err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if gotNamespace != "team-a" {
		t.Fatalf("namespace = %q, want team-a", gotNamespace)
	}

	if _, err := d.ListContainers(context.Background(), ListOptions{Namespace: "prod"}); err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if gotNamespace != "prod" {
		t.Fatalf("namespace = %q, want prod", gotNamespace)
	}
}

func TestKubernetesListContainersError(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	client.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("api unavailable")
	})

	_, err := d.ListContainers(context.Background(), ListOptions{})
	if err == nil || !strings.Contains(err.Error(), "failed to list pods") || !strings.Contains(err.Error(), "api unavailable") {
		t.Fatalf("error = %v, want wrapped list failure", err)
	}
}

func TestKubernetesGetContainer(t *testing.T) {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "web",
			Namespace:         "default",
			UID:               "uid-1",
			Labels:            map[string]string{"app": "web"},
			CreationTimestamp: metav1.NewTime(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)),
		},
		Spec: corev1.PodSpec{
			NodeName: "node-a",
			Containers: []corev1.Container{{
				Name:    "web",
				Image:   "nginx:1.27",
				Command: []string{"/bin/sh"},
				Args:    []string{"-c", "nginx"},
				Env:     []corev1.EnvVar{{Name: "MODE", Value: "prod"}},
				Ports:   []corev1.ContainerPort{{ContainerPort: 80, HostPort: 8080, Protocol: corev1.ProtocolTCP, HostIP: "127.0.0.1"}},
				VolumeMounts: []corev1.VolumeMount{
					{Name: "data", MountPath: "/data", ReadOnly: true},
				},
			}},
		},
	}
	d, _ := newFakeKubernetesDriver(t, pod)

	got, err := d.GetContainer(context.Background(), "default/web")
	if err != nil {
		t.Fatalf("GetContainer: %v", err)
	}
	if got.ID != "default/web" || got.Name != "web" || got.Image != "nginx:1.27" {
		t.Fatalf("unexpected container: %+v", got)
	}
	if len(got.Command) != 1 || len(got.Args) != 2 {
		t.Fatalf("command/args not mapped: %+v", got)
	}
	if len(got.Env) != 1 || got.Env[0].Name != "MODE" || got.Env[0].Value != "prod" {
		t.Fatalf("env not mapped: %+v", got.Env)
	}
	if len(got.Ports) != 1 || got.Ports[0].ContainerPort != 80 || got.Ports[0].Protocol != "TCP" {
		t.Fatalf("ports not mapped: %+v", got.Ports)
	}
	if len(got.Mounts) != 1 || got.Mounts[0].Source != "data" || !got.Mounts[0].ReadOnly {
		t.Fatalf("mounts not mapped: %+v", got.Mounts)
	}
	if got.PodID != "uid-1" || got.NodeName != "node-a" || got.State != container.ContainerStateUnknown {
		t.Fatalf("unexpected metadata: %+v", got)
	}

	byName, err := d.GetContainer(context.Background(), "web")
	if err != nil {
		t.Fatalf("GetContainer without namespace: %v", err)
	}
	if byName.Name != "web" {
		t.Fatalf("name = %q, want web", byName.Name)
	}
}

func TestKubernetesGetContainerErrors(t *testing.T) {
	d, _ := newFakeKubernetesDriver(t)

	_, err := d.GetContainer(context.Background(), "default/missing")
	if err == nil || !strings.Contains(err.Error(), "failed to get pod") {
		t.Fatalf("error = %v, want get pod failure", err)
	}

	empty := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: "default"}}
	d, _ = newFakeKubernetesDriver(t, empty)
	_, err = d.GetContainer(context.Background(), "default/empty")
	if err == nil || !strings.Contains(err.Error(), "container not found") {
		t.Fatalf("error = %v, want container not found", err)
	}
}

func TestKubernetesCreateContainer(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	var createdNamespace string
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		createdNamespace = pod.Namespace
		pod.UID = "uid-new"
		return true, pod, nil
	})

	input := &container.CreateContainerInput{
		Name:      "web",
		Image:     "nginx:1.27",
		Command:   []string{"/bin/sh"},
		Args:      []string{"-c", "nginx"},
		Env:       []container.EnvVar{{Name: "MODE", Value: "prod"}},
		Ports:     []container.PortMapping{{ContainerPort: 80, HostPort: 8080, Protocol: "TCP"}},
		Mounts:    []container.Mount{{Source: "data", Destination: "/data", ReadOnly: true}},
		Labels:    map[string]string{"app": "web"},
		Namespace: "team-b",
		PodID:     "node-x",
	}
	created, err := d.CreateContainer(context.Background(), input)
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if createdNamespace != "team-b" {
		t.Fatalf("created namespace = %q, want team-b", createdNamespace)
	}
	if created.ID != "uid-new/web" || created.Name != "web" || created.State != container.ContainerStateCreated {
		t.Fatalf("unexpected container: %+v", created)
	}
	if created.NodeName != "node-x" || created.PodID != "uid-new" {
		t.Fatalf("node/pod not mapped: %+v", created)
	}
	if len(created.Env) != 1 || len(created.Ports) != 1 || len(created.Mounts) != 1 {
		t.Fatalf("input not echoed back: %+v", created)
	}
}

func TestKubernetesCreateContainerDefaultNamespace(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	var createdNamespace string
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		pod := action.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		createdNamespace = pod.Namespace
		return true, pod, nil
	})

	if _, err := d.CreateContainer(context.Background(), &container.CreateContainerInput{Name: "web", Image: "nginx"}); err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if createdNamespace != "default" {
		t.Fatalf("created namespace = %q, want driver namespace", createdNamespace)
	}
}

func TestKubernetesCreateContainerError(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	client.PrependReactor("create", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("quota exceeded")
	})

	_, err := d.CreateContainer(context.Background(), &container.CreateContainerInput{Name: "web", Image: "nginx"})
	if err == nil || !strings.Contains(err.Error(), "failed to create pod") || !strings.Contains(err.Error(), "quota exceeded") {
		t.Fatalf("error = %v, want create failure", err)
	}
}

func TestKubernetesStartContainer(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	var binding *corev1.Binding
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "binding" {
			return false, nil, nil
		}
		binding = action.(k8stesting.CreateAction).GetObject().(*corev1.Binding)
		return true, nil, nil
	})

	if err := d.StartContainer(context.Background(), "default/web"); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	if binding == nil || binding.Name != "web" || binding.Namespace != "default" {
		t.Fatalf("binding = %+v, want web in default namespace", binding)
	}
}

func TestKubernetesStartContainerError(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	client.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "binding" {
			return false, nil, nil
		}
		return true, nil, fmt.Errorf("node is full")
	})

	err := d.StartContainer(context.Background(), "default/web")
	if err == nil || !strings.Contains(err.Error(), "node is full") {
		t.Fatalf("error = %v, want bind failure", err)
	}
}

func TestKubernetesStopContainer(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}}
	d, client := newFakeKubernetesDriver(t, pod)

	var gotName, gotNamespace string
	var gotGrace *int64
	client.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		deletion := action.(k8stesting.DeleteAction)
		gotName = deletion.GetName()
		gotNamespace = deletion.GetNamespace()
		gotGrace = deletion.GetDeleteOptions().GracePeriodSeconds
		return true, nil, nil
	})

	if err := d.StopContainer(context.Background(), "default/web", 30); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	if gotName != "web" || gotNamespace != "default" {
		t.Fatalf("deleted %s/%s, want default/web", gotNamespace, gotName)
	}
	if gotGrace == nil || *gotGrace != 30 {
		t.Fatalf("grace period = %v, want 30", gotGrace)
	}
}

func TestKubernetesStopContainerError(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("pod is protected")
	})

	if err := d.StopContainer(context.Background(), "default/web", 0); err == nil {
		t.Fatal("expected error when delete fails")
	}
}

func TestKubernetesDeleteContainer(t *testing.T) {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"}}
	d, client := newFakeKubernetesDriver(t, pod)

	var gotGrace *int64
	client.PrependReactor("delete", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		gotGrace = action.(k8stesting.DeleteAction).GetDeleteOptions().GracePeriodSeconds
		return true, nil, nil
	})

	if err := d.DeleteContainer(context.Background(), "default/web"); err != nil {
		t.Fatalf("DeleteContainer: %v", err)
	}
	if gotGrace != nil {
		t.Fatalf("grace period = %v, want none", gotGrace)
	}
}

func TestKubernetesDeleteContainerError(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)
	client.PrependReactor("delete", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, fmt.Errorf("pod is protected")
	})

	if err := d.DeleteContainer(context.Background(), "default/web"); err == nil {
		t.Fatal("expected error when delete fails")
	}
}

func TestKubernetesLogsContainer(t *testing.T) {
	d, client := newFakeKubernetesDriver(t)

	var logOptions *corev1.PodLogOptions
	client.PrependReactor("get", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "log" {
			return false, nil, nil
		}
		if generic, ok := action.(k8stesting.GenericAction); ok {
			logOptions = generic.GetValue().(*corev1.PodLogOptions)
		}
		return true, &corev1.Pod{}, nil
	})

	logs, err := d.LogsContainer(context.Background(), "default/web", LogsOptions{})
	if err != nil {
		t.Fatalf("LogsContainer: %v", err)
	}
	if logs != "fake logs" {
		t.Fatalf("logs = %q, want fake logs", logs)
	}
	if logOptions == nil || logOptions.Container != "web" || logOptions.TailLines == nil || *logOptions.TailLines != 100 {
		t.Fatalf("log options = %+v, want container web with default tail 100", logOptions)
	}

	if _, err := d.LogsContainer(context.Background(), "default/web", LogsOptions{Tail: 5}); err != nil {
		t.Fatalf("LogsContainer with tail: %v", err)
	}
	if logOptions == nil || logOptions.TailLines == nil || *logOptions.TailLines != 5 {
		t.Fatalf("log options = %+v, want tail 5", logOptions)
	}
}

func TestKubernetesExecContainer(t *testing.T) {
	installFakeCommands(t, "kubectl")
	setCommandOutput(t, "ok\n")
	t.Setenv("KUBECONFIG", "/tmp/orion-kubeconfig")

	d, _ := newFakeKubernetesDriver(t)
	output, err := d.ExecContainer(context.Background(), "default/web", []string{"echo", "hi"})
	if err != nil {
		t.Fatalf("ExecContainer: %v", err)
	}
	if output != "ok\n" {
		t.Fatalf("output = %q, want ok", output)
	}
	requireCall(t, "kubectl --kubeconfig /tmp/orion-kubeconfig exec -n default -it web -- echo hi")
}

func TestKubernetesExecContainerDefaultKubeconfig(t *testing.T) {
	installFakeCommands(t, "kubectl")
	t.Setenv("KUBECONFIG", "")

	d, _ := newFakeKubernetesDriver(t)
	if _, err := d.ExecContainer(context.Background(), "default/web", []string{"true"}); err != nil {
		t.Fatalf("ExecContainer: %v", err)
	}
	requireCall(t, "kubectl --kubeconfig /etc/orion/kubernetes.conf exec -n default -it web -- true")
}

func TestKubernetesExecContainerError(t *testing.T) {
	installFakeCommands(t, "kubectl")
	setCommandFailure(t, "exec failed: permission denied", "kubectl")

	d, _ := newFakeKubernetesDriver(t)
	_, err := d.ExecContainer(context.Background(), "default/web", []string{"true"})
	if err == nil || !strings.Contains(err.Error(), "exec failed") || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("error = %v, want exec failure with stderr", err)
	}
}

func TestKubernetesImages(t *testing.T) {
	d, _ := newFakeKubernetesDriver(t)
	ctx := context.Background()

	if _, err := d.ListImages(ctx, ListOptions{}); err == nil || !strings.Contains(err.Error(), "use kubectl to list images") {
		t.Fatalf("error = %v, want unsupported list images", err)
	}

	installFakeCommands(t, "crictl")
	if err := d.PullImage(ctx, "docker.io/library/nginx:1.27"); err != nil {
		t.Fatalf("PullImage: %v", err)
	}
	requireCall(t, "crictl pull docker.io/library/nginx:1.27")

	if err := d.DeleteImage(ctx, "docker.io/library/nginx:1.27"); err != nil {
		t.Fatalf("DeleteImage: %v", err)
	}
	requireCall(t, "crictl rmi docker.io/library/nginx:1.27")
}

func TestKubernetesImageErrors(t *testing.T) {
	installFakeCommands(t, "crictl")
	setCommandFailure(t, "image not found", "crictl")

	d, _ := newFakeKubernetesDriver(t)
	ctx := context.Background()

	err := d.PullImage(ctx, "missing:1")
	if err == nil || !strings.Contains(err.Error(), "crictl pull failed") || !strings.Contains(err.Error(), "image not found") {
		t.Fatalf("pull error = %v, want crictl pull failure", err)
	}

	err = d.DeleteImage(ctx, "missing:1")
	if err == nil || !strings.Contains(err.Error(), "crictl rmi failed") || !strings.Contains(err.Error(), "image not found") {
		t.Fatalf("delete error = %v, want crictl rmi failure", err)
	}
}

func TestKubernetesClose(t *testing.T) {
	d, _ := newFakeKubernetesDriver(t)
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSplitID(t *testing.T) {
	cases := []struct {
		id        string
		namespace string
		name      string
	}{
		{"default/web", "default", "web"},
		{"a/b/c", "a/b", "c"},
		{"web", "default", "web"},
		{"", "default", ""},
	}
	for _, tc := range cases {
		namespace, name := splitID(tc.id)
		if namespace != tc.namespace || name != tc.name {
			t.Fatalf("splitID(%q) = %q/%q, want %q/%q", tc.id, namespace, name, tc.namespace, tc.name)
		}
	}
}

func TestContainerStateFromK8s(t *testing.T) {
	cases := []struct {
		name  string
		state corev1.ContainerState
		want  container.ContainerState
	}{
		{"running", corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}, container.ContainerStateRunning},
		{"terminated", corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}, container.ContainerStateStopped},
		{"waiting", corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull"}}, container.ContainerStateUnknown},
		{"empty", corev1.ContainerState{}, container.ContainerStateUnknown},
	}
	for _, tc := range cases {
		if got := containerStateFromK8s(tc.state); got != tc.want {
			t.Fatalf("%s state = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestEnvVarsRoundTrip(t *testing.T) {
	converted := containerEnvToK8s([]container.EnvVar{{Name: "A", Value: "1"}, {Name: "B", ValueFrom: "secret"}})
	if len(converted) != 2 || converted[0].Name != "A" || converted[0].Value != "1" {
		t.Fatalf("containerEnvToK8s = %+v", converted)
	}
	if converted[1].ValueFrom != nil {
		t.Fatalf("valueFrom should not be mapped onto core env vars: %+v", converted[1])
	}

	back := envVarsToContainer([]corev1.EnvVar{{Name: "A", Value: "1"}})
	if len(back) != 1 || back[0].Name != "A" || back[0].Value != "1" {
		t.Fatalf("envVarsToContainer = %+v", back)
	}
	if empty := envVarsToContainer(nil); len(empty) != 0 {
		t.Fatalf("nil env converted to %+v", empty)
	}
}

func TestPortsRoundTrip(t *testing.T) {
	converted := containerPortsToK8s([]container.PortMapping{{ContainerPort: 80, HostPort: 8080, Protocol: "TCP", HostIP: "127.0.0.1"}})
	if len(converted) != 1 || converted[0].ContainerPort != 80 || converted[0].HostPort != 8080 {
		t.Fatalf("containerPortsToK8s = %+v", converted)
	}
	if converted[0].Protocol != corev1.ProtocolTCP || converted[0].HostIP != "127.0.0.1" {
		t.Fatalf("protocol/host IP not mapped: %+v", converted[0])
	}

	back := portsToContainer(converted)
	if len(back) != 1 || back[0].ContainerPort != 80 || back[0].HostPort != 8080 || back[0].Protocol != "TCP" {
		t.Fatalf("portsToContainer = %+v", back)
	}
	if empty := portsToContainer(nil); len(empty) != 0 {
		t.Fatalf("nil ports converted to %+v", empty)
	}
}

func TestMountsRoundTrip(t *testing.T) {
	converted := containerMountsToK8s([]container.Mount{{Source: "data", Destination: "/data", ReadOnly: true}})
	if len(converted) != 1 || converted[0].Name != "data" || converted[0].MountPath != "/data" || !converted[0].ReadOnly {
		t.Fatalf("containerMountsToK8s = %+v", converted)
	}

	back := mountsToContainer(converted)
	if len(back) != 1 || back[0].Source != "data" || back[0].Destination != "/data" || !back[0].ReadOnly {
		t.Fatalf("mountsToContainer = %+v", back)
	}
	if empty := mountsToContainer(nil); len(empty) != 0 {
		t.Fatalf("nil mounts converted to %+v", empty)
	}
}

func TestLabelsToSelector(t *testing.T) {
	if got := labelsToSelector(map[string]string{"app": "web"}); got != "" {
		t.Fatalf("labelsToSelector = %q, want empty selector", got)
	}
	if got := labelsToSelector(nil); got != "" {
		t.Fatalf("labelsToSelector(nil) = %q, want empty selector", got)
	}
}
