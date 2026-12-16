package driver

import (
	"context"
	"strings"
	"testing"

	"github.com/horizon/orion/plugins/containers/container"
)

func TestNewContainerdDriverDefaultsAddress(t *testing.T) {
	d, err := NewContainerdDriver(Config{})
	if err != nil {
		t.Fatalf("NewContainerdDriver: %v", err)
	}
	driver, ok := d.(*ContainerdDriver)
	if !ok {
		t.Fatalf("driver type = %T, want *ContainerdDriver", d)
	}
	if driver.address != "/run/containerd/containerd.sock" {
		t.Fatalf("address = %q, want default socket", driver.address)
	}
}

func TestNewContainerdDriverUsesConfiguredAddress(t *testing.T) {
	d, err := NewContainerdDriver(Config{Address: "/run/custom.sock"})
	if err != nil {
		t.Fatalf("NewContainerdDriver: %v", err)
	}
	if d.(*ContainerdDriver).address != "/run/custom.sock" {
		t.Fatalf("address = %q, want configured socket", d.(*ContainerdDriver).address)
	}
}

func TestContainerdListContainers(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "NAME TYPE\nctr-1 io.containerd.runtime.v2.task\nctr-2 io.containerd.runtime.v2.task\n\n")

	d, err := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err != nil {
		t.Fatalf("NewContainerdDriver: %v", err)
	}
	containers, err := d.ListContainers(context.Background(), ListOptions{})
	if err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	if len(containers) != 2 {
		t.Fatalf("containers = %+v, want two entries", containers)
	}
	first := containers[0]
	if first.ID != "ctr-1" || first.Name != "ctr-1" || first.Image != "io.containerd.runtime.v2.task" {
		t.Fatalf("unexpected container: %+v", first)
	}
	if first.State != container.ContainerStateUnknown {
		t.Fatalf("state = %q, want UNKNOWN", first.State)
	}
	requireCall(t, "ctr -a /run/containerd.sock containers list")
}

func TestContainerdListContainersAll(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "NAME TYPE\nctr-1 image\n")

	d, _ := NewContainerdDriver(Config{})
	if _, err := d.ListContainers(context.Background(), ListOptions{All: true}); err != nil {
		t.Fatalf("ListContainers: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd/containerd.sock containers list -a")
}

func TestContainerdListContainersError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "socket missing", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if _, err := d.ListContainers(context.Background(), ListOptions{}); err == nil {
		t.Fatal("expected error when ctr fails")
	} else if !strings.Contains(err.Error(), "ctr containers list failed") {
		t.Fatalf("error = %v, want wrapped ctr failure", err)
	}
}

func TestContainerdGetContainer(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, `{"ID":"ctr-1","Name":"ctr-1","Image":"docker.io/library/nginx:latest","Labels":{"app":"web"}}`)

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	got, err := d.GetContainer(context.Background(), "ctr-1")
	if err != nil {
		t.Fatalf("GetContainer: %v", err)
	}
	if got.ID != "ctr-1" || got.Name != "ctr-1" || got.Image != "docker.io/library/nginx:latest" {
		t.Fatalf("unexpected container: %+v", got)
	}
	if got.Labels["app"] != "web" || got.State != container.ContainerStateUnknown {
		t.Fatalf("unexpected metadata: %+v", got)
	}
	requireCall(t, "ctr -a /run/containerd.sock containers info ctr-1")
}

func TestContainerdGetContainerCommandError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if _, err := d.GetContainer(context.Background(), "missing"); err == nil {
		t.Fatal("expected error when ctr info fails")
	}
}

func TestContainerdGetContainerInvalidJSON(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "not-json")

	d, _ := NewContainerdDriver(Config{})
	_, err := d.GetContainer(context.Background(), "ctr-1")
	if err == nil || !strings.Contains(err.Error(), "failed to parse container info") {
		t.Fatalf("error = %v, want parse failure", err)
	}
}

func TestContainerdCreateContainer(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	input := &container.CreateContainerInput{
		Name:    "web",
		Image:   "nginx:1",
		Command: []string{"/bin/sh"},
		Args:    []string{"-c", "true"},
		Env:     []container.EnvVar{{Name: "A", Value: "1"}},
		Ports:   []container.PortMapping{{ContainerPort: 80, HostPort: 8080, Protocol: "tcp"}},
		Mounts: []container.Mount{
			{Source: "/data", Destination: "/mnt"},
			{Source: "/cache", Destination: "/cache", ReadOnly: true},
		},
		Labels: map[string]string{"app": "web"},
	}
	created, err := d.CreateContainer(context.Background(), input)
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if created.ID != "web" || created.Name != "web" || created.Image != "nginx:1" {
		t.Fatalf("unexpected container: %+v", created)
	}
	if created.State != container.ContainerStateCreated {
		t.Fatalf("state = %q, want CREATED", created.State)
	}
	if len(created.Mounts) != 2 || len(created.Ports) != 1 || created.Labels["app"] != "web" {
		t.Fatalf("input not echoed back: %+v", created)
	}
	requireCall(t, "ctr -a /run/containerd.sock containers create --label app=web -m /data:/mnt -m /cache:/cache --readonly nginx:1 web --env A=1 -p 8080:80/tcp")
}

func TestContainerdCreateContainerDefaultsName(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{})
	created, err := d.CreateContainer(context.Background(), &container.CreateContainerInput{Image: "busybox:1"})
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	if !strings.HasPrefix(created.Name, "container-") {
		t.Fatalf("name = %q, want generated container- prefix", created.Name)
	}
	if created.ID != created.Name {
		t.Fatalf("id = %q, want name %q", created.ID, created.Name)
	}
}

func TestContainerdCreateContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	_, err := d.CreateContainer(context.Background(), &container.CreateContainerInput{Image: "busybox:1"})
	if err == nil || !strings.Contains(err.Error(), "ctr container create failed") {
		t.Fatalf("error = %v, want create failure", err)
	}
}

func TestContainerdStartContainer(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.StartContainer(context.Background(), "ctr-1"); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks start -d ctr-1")
}

func TestContainerdStartContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "task not found", "ctr")

	d, _ := NewContainerdDriver(Config{})
	err := d.StartContainer(context.Background(), "ctr-1")
	if err == nil || !strings.Contains(err.Error(), "ctr task start failed") || !strings.Contains(err.Error(), "task not found") {
		t.Fatalf("error = %v, want start failure with output", err)
	}
}

func TestContainerdStopContainer(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.StopContainer(context.Background(), "ctr-1", 5); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks kill ctr-1 --timeout 5")
}

func TestContainerdStopContainerWithoutTimeout(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.StopContainer(context.Background(), "ctr-1", 0); err != nil {
		t.Fatalf("StopContainer: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks kill ctr-1")
}

func TestContainerdStopContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if err := d.StopContainer(context.Background(), "ctr-1", 1); err == nil {
		t.Fatal("expected error when ctr kill fails")
	}
}

func TestContainerdDeleteContainer(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.DeleteContainer(context.Background(), "ctr-1"); err != nil {
		t.Fatalf("DeleteContainer: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock containers rm ctr-1")
}

func TestContainerdDeleteContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if err := d.DeleteContainer(context.Background(), "ctr-1"); err == nil {
		t.Fatal("expected error when ctr rm fails")
	}
}

func TestContainerdLogsContainerCombinesStreams(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "out")
	t.Setenv("ORION_TEST_STDERR", "err")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	logs, err := d.LogsContainer(context.Background(), "ctr-1", LogsOptions{Stdout: true, Stderr: true, Tail: 10, Since: "1h"})
	if err != nil {
		t.Fatalf("LogsContainer: %v", err)
	}
	if logs != "outerr" {
		t.Fatalf("logs = %q, want stdout followed by stderr", logs)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks logs ctr-1 --tail 10 --since 1h")
}

func TestContainerdLogsContainerStreamSelection(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "out")
	t.Setenv("ORION_TEST_STDERR", "err")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})

	stdoutOnly, err := d.LogsContainer(context.Background(), "ctr-1", LogsOptions{Stdout: true})
	if err != nil {
		t.Fatalf("LogsContainer stdout: %v", err)
	}
	if stdoutOnly != "out" {
		t.Fatalf("stdout-only logs = %q, want out", stdoutOnly)
	}

	stderrOnly, err := d.LogsContainer(context.Background(), "ctr-1", LogsOptions{Stderr: true})
	if err != nil {
		t.Fatalf("LogsContainer stderr: %v", err)
	}
	if stderrOnly != "err" {
		t.Fatalf("stderr-only logs = %q, want err", stderrOnly)
	}

	none, err := d.LogsContainer(context.Background(), "ctr-1", LogsOptions{})
	if err != nil {
		t.Fatalf("LogsContainer none: %v", err)
	}
	if none != "" {
		t.Fatalf("logs without streams = %q, want empty", none)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks logs ctr-1")
}

func TestContainerdLogsContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	_, err := d.LogsContainer(context.Background(), "ctr-1", LogsOptions{Stdout: true})
	if err == nil || !strings.Contains(err.Error(), "ctr logs failed") {
		t.Fatalf("error = %v, want logs failure", err)
	}
}

func TestContainerdExecContainer(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "hello\n")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	output, err := d.ExecContainer(context.Background(), "ctr-1", []string{"echo", "hi"})
	if err != nil {
		t.Fatalf("ExecContainer: %v", err)
	}
	if output != "hello\n" {
		t.Fatalf("output = %q, want hello", output)
	}
	requireCall(t, "ctr -a /run/containerd.sock tasks exec --id ctr-1 -- echo hi")
}

func TestContainerdExecContainerError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "no such container", "ctr")

	d, _ := NewContainerdDriver(Config{})
	_, err := d.ExecContainer(context.Background(), "ctr-1", []string{"true"})
	if err == nil || !strings.Contains(err.Error(), "ctr exec failed") || !strings.Contains(err.Error(), "no such container") {
		t.Fatalf("error = %v, want exec failure with output", err)
	}
}

func TestContainerdListImages(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandOutput(t, "REF TYPE\ndocker.io/library/nginx:1.27 application/vnd.oci.image.manifest.v1+json\nsha256:abc application/vnd.oci.image.manifest.v1+json\n")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	images, err := d.ListImages(context.Background(), ListOptions{})
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}
	if len(images) != 2 {
		t.Fatalf("images = %+v, want two entries", images)
	}
	if images[0].ID != "docker.io/library/nginx:1.27" || images[0].Repository != "docker.io/library/nginx" || images[0].Tag != "latest" {
		t.Fatalf("unexpected image: %+v", images[0])
	}
	requireCall(t, "ctr -a /run/containerd.sock images list")
}

func TestContainerdListImagesError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if _, err := d.ListImages(context.Background(), ListOptions{}); err == nil {
		t.Fatal("expected error when ctr images list fails")
	}
}

func TestContainerdPullImage(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.PullImage(context.Background(), "docker.io/library/redis:7"); err != nil {
		t.Fatalf("PullImage: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock images pull docker.io/library/redis:7")
}

func TestContainerdPullImageError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if err := d.PullImage(context.Background(), "redis:7"); err == nil {
		t.Fatal("expected error when ctr pull fails")
	}
}

func TestContainerdDeleteImage(t *testing.T) {
	installFakeCommands(t, "ctr")

	d, _ := NewContainerdDriver(Config{Address: "/run/containerd.sock"})
	if err := d.DeleteImage(context.Background(), "redis:7"); err != nil {
		t.Fatalf("DeleteImage: %v", err)
	}
	requireCall(t, "ctr -a /run/containerd.sock images rm redis:7")
}

func TestContainerdDeleteImageError(t *testing.T) {
	installFakeCommands(t, "ctr")
	setCommandFailure(t, "", "ctr")

	d, _ := NewContainerdDriver(Config{})
	if err := d.DeleteImage(context.Background(), "redis:7"); err == nil {
		t.Fatal("expected error when ctr image rm fails")
	}
}

func TestContainerdClose(t *testing.T) {
	d, _ := NewContainerdDriver(Config{})
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestParseCtrContainers(t *testing.T) {
	parsed := parseCtrContainers("NAME TYPE\none image\ntwo image\n\nnotenough\n")
	if len(parsed) != 2 {
		t.Fatalf("parsed = %+v, want two containers", parsed)
	}
	if parsed[1].ID != "two" || parsed[1].Image != "image" {
		t.Fatalf("second container = %+v", parsed[1])
	}
	if empty := parseCtrContainers(""); len(empty) != 0 {
		t.Fatalf("empty output parsed to %+v", empty)
	}
}

func TestParseCtrImages(t *testing.T) {
	parsed := parseCtrImages("REF TYPE\nregistry.local:5000/team/app:2.0 manifest\n\nshort\n")
	if len(parsed) != 1 {
		t.Fatalf("parsed = %+v, want one image", parsed)
	}
	if parsed[0].Repository != "registry.local" || parsed[0].Tag != "latest" {
		t.Fatalf("unexpected image: %+v", parsed[0])
	}
	if empty := parseCtrImages("REF TYPE\n"); len(empty) != 0 {
		t.Fatalf("header-only output parsed to %+v", empty)
	}
}

func TestRandomID(t *testing.T) {
	first := randomID()
	second := randomID()
	if first == "" || second == "" {
		t.Fatalf("randomID returned empty values: %q %q", first, second)
	}
}
