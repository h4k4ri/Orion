package application

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/services/orion-identity/internal/domain"
	"github.com/horizon/orion/services/orion-identity/internal/ports"
	"golang.org/x/crypto/bcrypt"
)

type baseStore struct {
	user         domain.User
	data         domain.BootstrapData
	userOK       bool
	tokens       map[string]domain.TokenRecord
	saveTokenErr error
}

func (s *baseStore) FindUserByUsername(context.Context, string) (domain.User, domain.BootstrapData, bool) {
	return s.user, s.data, s.userOK
}

func (s *baseStore) SaveToken(_ context.Context, record domain.TokenRecord) error {
	if s.saveTokenErr != nil {
		return s.saveTokenErr
	}
	if s.tokens == nil {
		s.tokens = map[string]domain.TokenRecord{}
	}
	s.tokens[record.Token.Value] = record
	return nil
}

func (s *baseStore) FindToken(_ context.Context, value string) (domain.TokenRecord, bool) {
	record, ok := s.tokens[value]
	return record, ok
}

type fakeStore struct {
	*baseStore
	users            []domain.User
	projects         []domain.Project
	listUsersErr     error
	listProjectsErr  error
	getUserErr       error
	getProjectErr    error
	saveUserErr      error
	saveProjectErr   error
	deleteUserErr    error
	deleteProjectErr error
	assignErr        error
	assignments      []domain.ProjectRoleAssignment
}

func (s *fakeStore) ListUsers(context.Context) ([]domain.User, error) {
	if s.listUsersErr != nil {
		return nil, s.listUsersErr
	}
	return s.users, nil
}

func (s *fakeStore) GetUserByID(_ context.Context, id string) (domain.User, error) {
	if s.getUserErr != nil {
		return domain.User{}, s.getUserErr
	}
	for _, user := range s.users {
		if user.ID == id {
			return user, nil
		}
	}
	return domain.User{}, ports.ErrUserRecordNotFound
}

func (s *fakeStore) SaveUser(_ context.Context, user domain.User) error {
	if s.saveUserErr != nil {
		return s.saveUserErr
	}
	s.users = append(s.users, user)
	return nil
}

func (s *fakeStore) DeleteUser(_ context.Context, id string) error {
	return s.deleteUserErr
}

func (s *fakeStore) ListProjects(context.Context) ([]domain.Project, error) {
	if s.listProjectsErr != nil {
		return nil, s.listProjectsErr
	}
	return s.projects, nil
}

func (s *fakeStore) GetProject(_ context.Context, id string) (domain.Project, error) {
	if s.getProjectErr != nil {
		return domain.Project{}, s.getProjectErr
	}
	for _, project := range s.projects {
		if project.ID == id {
			return project, nil
		}
	}
	return domain.Project{}, ports.ErrProjectRecordNotFound
}

func (s *fakeStore) SaveProject(_ context.Context, project domain.Project) error {
	if s.saveProjectErr != nil {
		return s.saveProjectErr
	}
	s.projects = append(s.projects, project)
	return nil
}

func (s *fakeStore) DeleteProject(_ context.Context, id string) error {
	return s.deleteProjectErr
}

func (s *fakeStore) AssignProjectRole(_ context.Context, assignment domain.ProjectRoleAssignment) error {
	if s.assignErr != nil {
		return s.assignErr
	}
	s.assignments = append(s.assignments, assignment)
	return nil
}

func authenticateRequest(username, password, scopeType, projectID string) domain.AuthenticateRequest {
	req := domain.AuthenticateRequest{Username: username, Password: password}
	req.Scope.Type = authn.ScopeType(scopeType)
	req.Scope.ProjectID = projectID
	return req
}

func TestAuthenticateIssuesProjectToken(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	store := &baseStore{
		user:   domain.User{ID: "usr_1", Username: "alice", Password: string(hash)},
		userOK: true,
		data: domain.BootstrapData{
			UserRolesByProject: map[string][]authn.Role{"proj_1": {authn.RoleMember}},
		},
	}
	service := NewService(store, staticCatalog{}, time.Hour)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	service.currentTimeUTC = func() time.Time { return now }

	token, err := service.Authenticate(context.Background(), authenticateRequest("alice", "secret", "project", "proj_1"))
	if err != nil {
		t.Fatal(err)
	}
	if token.Value == "" || !strings.HasPrefix(token.Value, "tok") {
		t.Fatalf("token value = %q", token.Value)
	}
	if token.Actor.UserID != "usr_1" || token.Actor.Username != "alice" {
		t.Fatalf("actor = %#v", token.Actor)
	}
	if token.Actor.Scope.Type != authn.ScopeTypeProject || token.Actor.Scope.ProjectID != "proj_1" {
		t.Fatalf("scope = %#v", token.Actor.Scope)
	}
	if !authn.HasRole(token.Actor.Roles, authn.RoleMember) {
		t.Fatalf("roles = %#v", token.Actor.Roles)
	}
	if !token.IssuedAt.Equal(now) || !token.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("timestamps = %v / %v", token.IssuedAt, token.ExpiresAt)
	}
	if len(token.Catalog) != 1 || token.Catalog[0].Name != "identity" {
		t.Fatalf("catalog entries = %#v", token.Catalog)
	}
	if _, ok := store.tokens[token.Value]; !ok {
		t.Fatal("token was not persisted")
	}
}

func TestAuthenticateSystemScopeAndPlaintextPassword(t *testing.T) {
	store := &baseStore{
		user:   domain.User{ID: "usr_admin", Username: "admin", Password: "orion-admin"},
		userOK: true,
		data: domain.BootstrapData{
			SystemRoles: []authn.Role{authn.RoleAdmin},
		},
	}
	service := NewService(store, staticCatalog{}, time.Minute)

	token, err := service.Authenticate(context.Background(), authenticateRequest("admin", "orion-admin", "system", ""))
	if err != nil {
		t.Fatal(err)
	}
	if token.Actor.Scope.Type != authn.ScopeTypeSystem {
		t.Fatalf("scope = %#v", token.Actor.Scope)
	}
	if !authn.HasRole(token.Actor.Roles, authn.RoleAdmin) {
		t.Fatalf("roles = %#v", token.Actor.Roles)
	}
}

func TestAuthenticateFailures(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	base := func() *baseStore {
		return &baseStore{
			user:   domain.User{ID: "usr_1", Username: "alice", Password: string(hash)},
			userOK: true,
			data: domain.BootstrapData{
				UserRolesByProject: map[string][]authn.Role{"proj_1": {authn.RoleMember}},
			},
		}
	}

	tests := []struct {
		name string
		req  domain.AuthenticateRequest
		edit func(*baseStore)
		want error
	}{
		{
			name: "unknown user",
			req:  authenticateRequest("alice", "secret", "project", "proj_1"),
			edit: func(s *baseStore) { s.userOK = false },
			want: ErrInvalidCredentials,
		},
		{
			name: "wrong password",
			req:  authenticateRequest("alice", "nope", "project", "proj_1"),
			want: ErrInvalidCredentials,
		},
		{
			name: "unknown project",
			req:  authenticateRequest("alice", "secret", "project", "proj_missing"),
			want: ErrInvalidScope,
		},
		{
			name: "system scope without roles",
			req:  authenticateRequest("alice", "secret", "system", ""),
			want: ErrInvalidScope,
		},
		{
			name: "unknown scope type",
			req:  authenticateRequest("alice", "secret", "tenant", ""),
			want: ErrInvalidScope,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := base()
			if tt.edit != nil {
				tt.edit(store)
			}
			service := NewService(store, staticCatalog{}, time.Hour)
			_, err := service.Authenticate(context.Background(), tt.req)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestAuthenticatePropagatesStoreFailure(t *testing.T) {
	store := &baseStore{
		user:         domain.User{ID: "usr_1", Username: "alice", Password: "secret"},
		userOK:       true,
		saveTokenErr: errors.New("store down"),
		data: domain.BootstrapData{
			SystemRoles: []authn.Role{authn.RoleAdmin},
		},
	}
	service := NewService(store, staticCatalog{}, time.Hour)

	_, err := service.Authenticate(context.Background(), authenticateRequest("alice", "secret", "system", ""))
	if err == nil || err.Error() != "store down" {
		t.Fatalf("error = %v", err)
	}
}

func TestValidate(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	store := &baseStore{
		tokens: map[string]domain.TokenRecord{
			"tok_valid": {Token: authn.Token{Value: "tok_valid", ExpiresAt: now.Add(time.Minute), Actor: authn.Actor{UserID: "usr_1"}}},
			"tok_stale": {Token: authn.Token{Value: "tok_stale", ExpiresAt: now.Add(-time.Minute)}},
		},
	}
	service := NewService(store, staticCatalog{}, time.Hour)
	service.currentTimeUTC = func() time.Time { return now }

	token, err := service.Validate(context.Background(), "tok_valid")
	if err != nil {
		t.Fatal(err)
	}
	if token.Actor.UserID != "usr_1" {
		t.Fatalf("actor = %#v", token.Actor)
	}
	if _, err := service.Validate(context.Background(), "tok_stale"); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("error = %v, want ErrTokenExpired", err)
	}
	if _, err := service.Validate(context.Background(), "tok_missing"); !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("error = %v, want ErrTokenNotFound", err)
	}
}

func TestGetBootstrapData(t *testing.T) {
	store := &baseStore{
		user:   domain.User{ID: "usr_1", Username: "alice", Password: "secret"},
		userOK: true,
		data:   domain.BootstrapData{SystemRoles: []authn.Role{authn.RoleMember}},
	}
	service := NewService(store, staticCatalog{}, time.Hour)

	data, userID, err := service.GetBootstrapData(context.Background(), "alice", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if userID != "usr_1" || len(data.SystemRoles) != 1 {
		t.Fatalf("data = %#v userID = %q", data, userID)
	}
	if _, _, err := service.GetBootstrapData(context.Background(), "alice", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("error = %v, want ErrInvalidCredentials", err)
	}
}

func TestManagementRequiresManagementStore(t *testing.T) {
	service := NewService(&baseStore{}, staticCatalog{}, time.Hour)
	ctx := context.Background()

	checks := []struct {
		name string
		call func() error
	}{
		{"list users", func() error { _, err := service.ListUsers(ctx); return err }},
		{"create user", func() error {
			_, err := service.CreateUser(ctx, domain.CreateUserRequest{Username: "a", Password: "b"})
			return err
		}},
		{"delete user", func() error { return service.DeleteUser(ctx, "usr_1") }},
		{"list projects", func() error { _, err := service.ListProjects(ctx); return err }},
		{"create project", func() error {
			_, err := service.CreateProject(ctx, domain.CreateProjectRequest{Name: "p"})
			return err
		}},
		{"delete project", func() error { return service.DeleteProject(ctx, "proj_1") }},
		{"assign role", func() error {
			return service.AssignProjectRole(ctx, domain.ProjectRoleAssignment{UserID: "usr_1", ProjectID: "proj_1", Role: authn.RoleMember})
		}},
	}

	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			err := check.call()
			if err == nil || !strings.Contains(err.Error(), "not supported") {
				t.Fatalf("error = %v, want unsupported error", err)
			}
		})
	}
}

func TestCreateUserValidatesInputAndHashesPassword(t *testing.T) {
	store := &fakeStore{baseStore: &baseStore{}}
	service := NewService(store, staticCatalog{}, time.Hour)

	if _, err := service.CreateUser(context.Background(), domain.CreateUserRequest{Username: "", Password: "x"}); err == nil {
		t.Fatal("empty username must fail")
	}
	if _, err := service.CreateUser(context.Background(), domain.CreateUserRequest{Username: "x"}); err == nil {
		t.Fatal("empty password must fail")
	}
	if _, err := service.CreateUser(context.Background(), domain.CreateUserRequest{Username: "x", Password: strings.Repeat("a", 73)}); err == nil {
		t.Fatal("password over bcrypt limit must fail")
	}

	user, err := service.CreateUser(context.Background(), domain.CreateUserRequest{Username: "alice", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(user.ID, "usr") || user.Username != "alice" {
		t.Fatalf("user = %#v", user)
	}
	if user.Password == "secret" || bcrypt.CompareHashAndPassword([]byte(user.Password), []byte("secret")) != nil {
		t.Fatalf("password was not hashed: %q", user.Password)
	}
	if len(store.users) != 1 {
		t.Fatalf("stored users = %d, want 1", len(store.users))
	}

	store.saveUserErr = errors.New("duplicate")
	if _, err := service.CreateUser(context.Background(), domain.CreateUserRequest{Username: "bob", Password: "secret"}); err == nil {
		t.Fatal("store failure must be propagated")
	}
}

func TestDeleteUserErrors(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{baseStore: &baseStore{}, users: []domain.User{{ID: "usr_1", Username: "alice"}}}
	service := NewService(store, staticCatalog{}, time.Hour)

	if err := service.DeleteUser(ctx, "usr_1"); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteUser(ctx, "usr_missing"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("error = %v, want ErrUserNotFound", err)
	}
	store.getUserErr = errors.New("boom")
	if err := service.DeleteUser(ctx, "usr_1"); err == nil || err.Error() != "boom" {
		t.Fatalf("error = %v, want boom", err)
	}
	store.getUserErr = nil
	store.deleteUserErr = errors.New("delete failed")
	if err := service.DeleteUser(ctx, "usr_1"); err == nil || err.Error() != "delete failed" {
		t.Fatalf("error = %v, want delete failed", err)
	}
}

func TestListUsersAndProjects(t *testing.T) {
	store := &fakeStore{
		baseStore: &baseStore{},
		users:     []domain.User{{ID: "usr_1"}},
		projects:  []domain.Project{{ID: "proj_1", Name: "one"}},
	}
	service := NewService(store, staticCatalog{}, time.Hour)

	users, err := service.ListUsers(context.Background())
	if err != nil || len(users) != 1 {
		t.Fatalf("users = %#v err = %v", users, err)
	}
	projects, err := service.ListProjects(context.Background())
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %#v err = %v", projects, err)
	}

	store.listUsersErr = errors.New("users down")
	store.listProjectsErr = errors.New("projects down")
	if _, err := service.ListUsers(context.Background()); err == nil {
		t.Fatal("list users error not propagated")
	}
	if _, err := service.ListProjects(context.Background()); err == nil {
		t.Fatal("list projects error not propagated")
	}
}

func TestCreateProject(t *testing.T) {
	store := &fakeStore{baseStore: &baseStore{}}
	service := NewService(store, staticCatalog{}, time.Hour)

	if _, err := service.CreateProject(context.Background(), domain.CreateProjectRequest{}); err == nil {
		t.Fatal("empty name must fail")
	}
	project, err := service.CreateProject(context.Background(), domain.CreateProjectRequest{Name: "engineering"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(project.ID, "proj") || project.Name != "engineering" {
		t.Fatalf("project = %#v", project)
	}
	store.saveProjectErr = errors.New("save failed")
	if _, err := service.CreateProject(context.Background(), domain.CreateProjectRequest{Name: "ops"}); err == nil {
		t.Fatal("save error must be propagated")
	}
}

func TestDeleteProjectErrors(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{baseStore: &baseStore{}, projects: []domain.Project{{ID: "proj_1"}}}
	service := NewService(store, staticCatalog{}, time.Hour)

	if err := service.DeleteProject(ctx, "proj_1"); err != nil {
		t.Fatal(err)
	}
	if err := service.DeleteProject(ctx, "proj_missing"); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("error = %v, want ErrProjectNotFound", err)
	}
	store.getProjectErr = errors.New("boom")
	if err := service.DeleteProject(ctx, "proj_1"); err == nil || err.Error() != "boom" {
		t.Fatalf("error = %v, want boom", err)
	}
	store.getProjectErr = nil
	store.deleteProjectErr = errors.New("delete failed")
	if err := service.DeleteProject(ctx, "proj_1"); err == nil || err.Error() != "delete failed" {
		t.Fatalf("error = %v, want delete failed", err)
	}
}

func TestAssignProjectRoleValidation(t *testing.T) {
	ctx := context.Background()
	store := &fakeStore{
		baseStore: &baseStore{},
		users:     []domain.User{{ID: "usr_1"}},
		projects:  []domain.Project{{ID: "proj_1"}},
	}
	service := NewService(store, staticCatalog{}, time.Hour)

	valid := domain.ProjectRoleAssignment{UserID: "usr_1", ProjectID: "proj_1", Role: authn.RoleReader}
	if err := service.AssignProjectRole(ctx, valid); err != nil {
		t.Fatal(err)
	}
	if len(store.assignments) != 1 || store.assignments[0] != valid {
		t.Fatalf("assignments = %#v", store.assignments)
	}

	invalidRole := valid
	invalidRole.Role = authn.Role("owner")
	if err := service.AssignProjectRole(ctx, invalidRole); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("error = %v, want ErrInvalidRole", err)
	}

	unknownUser := valid
	unknownUser.UserID = "usr_missing"
	if err := service.AssignProjectRole(ctx, unknownUser); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("error = %v, want ErrUserNotFound", err)
	}

	unknownProject := valid
	unknownProject.ProjectID = "proj_missing"
	if err := service.AssignProjectRole(ctx, unknownProject); !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("error = %v, want ErrProjectNotFound", err)
	}

	store.getUserErr = errors.New("user lookup failed")
	if err := service.AssignProjectRole(ctx, valid); err == nil || err.Error() != "user lookup failed" {
		t.Fatalf("error = %v, want user lookup failed", err)
	}
	store.getUserErr = nil
	store.getProjectErr = errors.New("project lookup failed")
	if err := service.AssignProjectRole(ctx, valid); err == nil || err.Error() != "project lookup failed" {
		t.Fatalf("error = %v, want project lookup failed", err)
	}
	store.getProjectErr = nil
	store.assignErr = errors.New("assign failed")
	if err := service.AssignProjectRole(ctx, valid); err == nil || err.Error() != "assign failed" {
		t.Fatalf("error = %v, want assign failed", err)
	}
}

type staticCatalog struct{}

func (staticCatalog) List(context.Context) []authn.CatalogEntry {
	return []authn.CatalogEntry{{Name: "identity", Type: "identity", PublicURL: "http://localhost:8081"}}
}
