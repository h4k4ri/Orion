package application

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/horizon/orion/libs/go/kit/compute"
	"github.com/horizon/orion/libs/go/kit/events"
	"github.com/horizon/orion/libs/go/kit/image"
	networkkit "github.com/horizon/orion/libs/go/kit/network"
	"github.com/horizon/orion/libs/go/kit/task"
	volumekit "github.com/horizon/orion/libs/go/kit/volume"
	natsadapter "github.com/horizon/orion/services/orion-compute/internal/adapters/nats"
	operationclient "github.com/horizon/orion/services/orion-compute/internal/adapters/operationclient"
	"github.com/horizon/orion/services/orion-compute/internal/ports"
)

type fakeServerStore struct {
	mu      sync.Mutex
	servers map[string]compute.Server
	tasks   map[string]task.Task
	byReq   map[string]task.Task

	saveServerErr    []error
	saveServerCalls  int
	getServerErr     error
	listServers      []compute.Server
	listErr          error
	deleteServerErr  error
	saveTaskErr      error
	getTaskErr       error
	getTaskByReqErr  error
	createTaskErr    error
	createTaskExists bool
	existingTask     task.Task

	deletedServers []string
	savedTasks     []task.Task
}

func newFakeServerStore() *fakeServerStore {
	return &fakeServerStore{
		servers: map[string]compute.Server{},
		tasks:   map[string]task.Task{},
		byReq:   map[string]task.Task{},
	}
}

func (s *fakeServerStore) SaveServer(_ context.Context, server compute.Server) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveServerCalls++
	if len(s.saveServerErr) > 0 {
		err := s.saveServerErr[0]
		s.saveServerErr = s.saveServerErr[1:]
		if err != nil {
			return err
		}
	}
	s.servers[server.ID] = server
	return nil
}

func (s *fakeServerStore) GetServer(_ context.Context, id string) (compute.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getServerErr != nil {
		return compute.Server{}, s.getServerErr
	}
	server, ok := s.servers[id]
	if !ok {
		return compute.Server{}, ports.ErrServerNotFound
	}
	return server, nil
}

func (s *fakeServerStore) ListServers(context.Context) ([]compute.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listServers != nil {
		return s.listServers, nil
	}
	items := make([]compute.Server, 0, len(s.servers))
	for _, server := range s.servers {
		items = append(items, server)
	}
	return items, nil
}

func (s *fakeServerStore) DeleteServer(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteServerErr != nil {
		return s.deleteServerErr
	}
	s.deletedServers = append(s.deletedServers, id)
	delete(s.servers, id)
	return nil
}

func (s *fakeServerStore) CreateTaskIfAbsent(_ context.Context, t task.Task) (task.Task, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.createTaskErr != nil {
		return task.Task{}, false, s.createTaskErr
	}
	if s.createTaskExists {
		return s.existingTask, false, nil
	}
	s.tasks[t.ID] = t
	s.byReq[t.Kind+"|"+t.RequestID] = t
	return t, true, nil
}

func (s *fakeServerStore) SaveTask(_ context.Context, t task.Task) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveTaskErr != nil {
		return s.saveTaskErr
	}
	s.tasks[t.ID] = t
	s.savedTasks = append(s.savedTasks, t)
	return nil
}

func (s *fakeServerStore) GetTask(_ context.Context, id string) (task.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getTaskErr != nil {
		return task.Task{}, s.getTaskErr
	}
	t, ok := s.tasks[id]
	if !ok {
		return task.Task{}, ports.ErrTaskNotFound
	}
	return t, nil
}

func (s *fakeServerStore) GetTaskByRequest(_ context.Context, kind, requestID string) (task.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getTaskByReqErr != nil {
		return task.Task{}, s.getTaskByReqErr
	}
	t, ok := s.byReq[kind+"|"+requestID]
	if !ok {
		return task.Task{}, ports.ErrTaskNotFound
	}
	return t, nil
}

type quotaCall struct {
	projectID string
	instances int
	vcpus     int
	ramMB     int
}

type quotaCapability struct {
	allocateErr error
	releaseErr  error
	allocations []quotaCall
	releases    []quotaCall
}

func (q *quotaCapability) AllocateProjectQuota(_ context.Context, projectID string, instances, vcpus, ramMB int) error {
	q.allocations = append(q.allocations, quotaCall{projectID, instances, vcpus, ramMB})
	return q.allocateErr
}

func (q *quotaCapability) ReleaseProjectQuota(_ context.Context, projectID string, instances, vcpus, ramMB int) error {
	q.releases = append(q.releases, quotaCall{projectID, instances, vcpus, ramMB})
	return q.releaseErr
}

type finalizerCall struct {
	resourceType string
	resourceID   string
	finalizer    string
}

type finalizerCapability struct {
	ensureErr  error
	removeErr  error
	listErr    error
	finalizers []string
	ensured    []finalizerCall
	removed    []finalizerCall
}

func (f *finalizerCapability) EnsureFinalizers(_ context.Context, resourceType, resourceID string, finalizers []string) error {
	for _, finalizer := range finalizers {
		f.ensured = append(f.ensured, finalizerCall{resourceType, resourceID, finalizer})
	}
	return f.ensureErr
}

func (f *finalizerCapability) RemoveFinalizer(_ context.Context, resourceType, resourceID, finalizer string) error {
	f.removed = append(f.removed, finalizerCall{resourceType, resourceID, finalizer})
	return f.removeErr
}

func (f *finalizerCapability) ListFinalizers(context.Context, string, string) ([]string, error) {
	return f.finalizers, f.listErr
}

type quotaServerStore struct {
	*fakeServerStore
	*quotaCapability
}

type finalizerServerStore struct {
	*fakeServerStore
	*finalizerCapability
}

type fullServerStore struct {
	*fakeServerStore
	*quotaCapability
	*finalizerCapability
}

type recordingPublisher struct {
	events []events.TaskEvent
	err    error
}

func (p *recordingPublisher) PublishTask(_ context.Context, event events.TaskEvent) error {
	p.events = append(p.events, event)
	return p.err
}

func (p *recordingPublisher) PublishResource(context.Context, events.ResourceEvent) error { return nil }

type configurableImageResolver struct {
	img image.Image
	err error
}

func (r configurableImageResolver) GetImage(context.Context, string) (image.Image, error) {
	return r.img, r.err
}

type configurableNetworkAllocator struct {
	results   []networkkit.Port
	errs      []error
	deleteErr []error
	created   int
	deleted   []string
	requests  []networkkit.CreatePortRequest
}

func (n *configurableNetworkAllocator) CreatePort(_ context.Context, req networkkit.CreatePortRequest) (networkkit.Port, error) {
	n.requests = append(n.requests, req)
	if len(n.errs) > 0 {
		err := n.errs[0]
		n.errs = n.errs[1:]
		if err != nil {
			return networkkit.Port{}, err
		}
	}
	n.created++
	if n.created <= len(n.results) {
		port := n.results[n.created-1]
		if port.ID == "" {
			port.ID = fmt.Sprintf("port-%d", n.created)
		}
		return port, nil
	}
	return networkkit.Port{ID: fmt.Sprintf("port-%d", n.created), NetworkID: req.NetworkID}, nil
}

func (n *configurableNetworkAllocator) DeletePort(_ context.Context, portID string) error {
	n.deleted = append(n.deleted, portID)
	if len(n.deleteErr) > 0 {
		err := n.deleteErr[0]
		n.deleteErr = n.deleteErr[1:]
		return err
	}
	return nil
}

type configurableVolumeManager struct {
	volume         volumekit.Volume
	getErr         error
	attachErr      error
	detachErr      error
	stateDetachErr error
	attachCalls    int
	detachCalls    int
}

func (v *configurableVolumeManager) GetVolume(context.Context, string) (volumekit.Volume, error) {
	return v.volume, v.getErr
}

func (v *configurableVolumeManager) CreateVolume(context.Context, volumekit.CreateVolumeRequest) (volumekit.Volume, error) {
	return v.volume, nil
}

func (v *configurableVolumeManager) DeleteVolume(context.Context, string) error { return nil }

func (v *configurableVolumeManager) AttachVolume(context.Context, string, string, string) (volumekit.Volume, error) {
	v.attachCalls++
	return v.volume, v.attachErr
}

func (v *configurableVolumeManager) DetachVolume(context.Context, string) (volumekit.Volume, error) {
	v.detachCalls++
	return v.volume, v.stateDetachErr
}

type configurableSelector struct {
	selection  ports.HostSelection
	selectErrs []error
	releaseErr error
	requests   []ports.SelectHostRequest
	releases   []ports.ReleaseHostRequest
}

func (s *configurableSelector) SelectHost(_ context.Context, req ports.SelectHostRequest) (ports.HostSelection, error) {
	s.requests = append(s.requests, req)
	if len(s.selectErrs) > 0 {
		err := s.selectErrs[0]
		s.selectErrs = s.selectErrs[1:]
		if err != nil {
			return ports.HostSelection{}, err
		}
	}
	if s.selection.HostID == "" {
		return ports.HostSelection{CellID: "cell-local", HostID: "host-local"}, nil
	}
	return s.selection, nil
}

func (s *configurableSelector) ReleaseHost(_ context.Context, req ports.ReleaseHostRequest) error {
	s.releases = append(s.releases, req)
	return s.releaseErr
}

type configurableExecutor struct {
	built        compute.Server
	buildErr     error
	observations map[string]ports.ServerObservation
	observeErrs  map[string]error
	observeErr   error
	deleteErr    error
	attachErr    error
	detachErr    error
	builds       int
	deletes      []string
	attaches     []string
	detaches     []string
}

func (e *configurableExecutor) BuildServer(_ context.Context, server compute.Server, _ image.Image, _ []networkkit.Port, _, _, _ int) (compute.Server, error) {
	e.builds++
	if e.buildErr != nil {
		return compute.Server{}, e.buildErr
	}
	if e.built.ID == "" {
		e.built = server
	}
	e.built.Status = "active"
	e.built.UpdatedAt = time.Now().UTC()
	return e.built, nil
}

func (e *configurableExecutor) DeleteServer(_ context.Context, server compute.Server) error {
	e.deletes = append(e.deletes, server.ID)
	return e.deleteErr
}

func (e *configurableExecutor) AttachVolume(_ context.Context, _ compute.Server, volume volumekit.Volume) error {
	e.attaches = append(e.attaches, volume.ID)
	return e.attachErr
}

func (e *configurableExecutor) DetachVolume(_ context.Context, _ compute.Server, volume volumekit.Volume) error {
	e.detaches = append(e.detaches, volume.ID)
	return e.detachErr
}

func (e *configurableExecutor) ObserveServer(_ context.Context, server compute.Server) (ports.ServerObservation, error) {
	if err, ok := e.observeErrs[server.ID]; ok {
		return ports.ServerObservation{}, err
	}
	if e.observeErr != nil {
		return ports.ServerObservation{}, e.observeErr
	}
	if observation, ok := e.observations[server.ID]; ok {
		return observation, nil
	}
	return ports.ServerObservation{}, nil
}

type fakeCommandPublisher struct {
	createErr      error
	desiredErr     error
	creates        int
	desireds       int
	lastBuild      natsadapter.BuildInstancePayload
	lastDesired    *natsadapter.DesiredInstance
	lastDeleted    string
	lastGeneration int64
}

func (p *fakeCommandPublisher) PublishInstanceCreate(_ context.Context, _, _, _ string, payload natsadapter.BuildInstancePayload) error {
	p.creates++
	p.lastBuild = payload
	return p.createErr
}

func (p *fakeCommandPublisher) PublishDesiredState(_ context.Context, _ string, generation int64, instance *natsadapter.DesiredInstance, deleted string) error {
	p.desireds++
	p.lastDesired = instance
	p.lastDeleted = deleted
	p.lastGeneration = generation
	return p.desiredErr
}

type fakeOperationClient struct {
	createResp     operationclient.OperationResponse
	createErr      error
	transitionErrs []error
	failErr        error
	creates        int
	transitions    []string
	fails          []string
}

func (c *fakeOperationClient) CreateOperation(_ context.Context, req operationclient.CreateOperationRequest) (operationclient.OperationResponse, error) {
	c.creates++
	if c.createErr != nil {
		return operationclient.OperationResponse{}, c.createErr
	}
	resp := c.createResp
	if resp.ID == "" {
		resp.ID = "op-1"
	}
	resp.ResourceID = req.ResourceID
	resp.RequestID = req.RequestID
	return resp, nil
}

func (c *fakeOperationClient) TransitionOperation(_ context.Context, id, state, _ string, _ []byte) error {
	c.transitions = append(c.transitions, state)
	if len(c.transitionErrs) > 0 {
		err := c.transitionErrs[0]
		c.transitionErrs = c.transitionErrs[1:]
		return err
	}
	return nil
}

func (c *fakeOperationClient) FailOperation(_ context.Context, id, message string) error {
	c.fails = append(c.fails, message)
	return c.failErr
}

type testDeps struct {
	store     ports.Store
	publisher *recordingPublisher
	cmd       *fakeCommandPublisher
	op        *fakeOperationClient
	images    ports.ImageResolver
	networks  *configurableNetworkAllocator
	volumes   *configurableVolumeManager
	selector  *configurableSelector
	executor  *configurableExecutor
}

func newDeps() *testDeps {
	return &testDeps{
		store:     newFakeServerStore(),
		publisher: &recordingPublisher{},
		cmd:       &fakeCommandPublisher{},
		op:        &fakeOperationClient{},
		images:    configurableImageResolver{img: image.Image{ID: "img-1", MinDiskGB: 1}},
		networks:  &configurableNetworkAllocator{},
		volumes:   &configurableVolumeManager{},
		selector:  &configurableSelector{},
		executor:  &configurableExecutor{observations: map[string]ports.ServerObservation{}, observeErrs: map[string]error{}},
	}
}

func (d *testDeps) service() *Service {
	return NewService(d.store, d.publisher, d.cmd, d.op, d.images, d.networks, d.volumes, d.selector, d.executor)
}

func baseRequest() compute.CreateServerRequest {
	return compute.CreateServerRequest{
		Name:     "srv",
		ImageID:  "img-1",
		Flavor:   "tiny",
		Networks: []string{"net-1"},
	}
}
