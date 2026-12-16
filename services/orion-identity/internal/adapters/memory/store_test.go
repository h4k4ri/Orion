package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/horizon/orion/libs/go/kit/authn"
	"github.com/horizon/orion/services/orion-identity/internal/domain"
	"github.com/horizon/orion/services/orion-identity/internal/ports"
)

func findUser(t *testing.T, store *Store, username string) domain.User {
	t.Helper()
	user, _, ok := store.FindUserByUsername(context.Background(), username)
	if !ok {
		t.Fatalf("user %q not found", username)
	}
	return user
}

func TestNewStoreSeedsAdminBootstrapData(t *testing.T) {
	store := NewStore()
	ctx := context.Background()

	user, data, ok := store.FindUserByUsername(ctx, "admin")
	if !ok {
		t.Fatal("admin user not seeded")
	}
	if user.ID == "" || user.Password != "orion-admin" {
		t.Fatalf("unexpected admin user: %#v", user)
	}
	if len(data.SystemRoles) != 3 {
		t.Fatalf("system roles = %#v", data.SystemRoles)
	}
	if _, ok := data.Projects["proj_admin"]; !ok {
		t.Fatal("admin project missing from bootstrap data")
	}
	if roles := data.UserRolesByProject["proj_admin"]; !authn.HasRole(roles, authn.RoleAdmin) {
		t.Fatalf("admin project roles = %#v", roles)
	}

	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Fatalf("users = %d, want 1", len(users))
	}
	projects, err := store.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ID != "proj_admin" {
		t.Fatalf("projects = %#v", projects)
	}
}

func TestFindUserByUsernameUnknown(t *testing.T) {
	store := NewStore()
	if _, _, ok := store.FindUserByUsername(context.Background(), "missing"); ok {
		t.Fatal("unknown user must not be found")
	}
}

func TestSaveUserRejectsDuplicateUsername(t *testing.T) {
	store := NewStore()
	ctx := context.Background()

	if err := store.SaveUser(ctx, domain.User{ID: "usr_1", Username: "alice", Password: "secret"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveUser(ctx, domain.User{ID: "usr_2", Username: "alice", Password: "other"}); err == nil {
		t.Fatal("duplicate username must fail")
	}
	if _, err := store.GetUserByID(ctx, "usr_2"); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("duplicate user must not be stored: err = %v", err)
	}
}

func TestGetUserByID(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	admin := findUser(t, store, "admin")

	user, err := store.GetUserByID(ctx, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "admin" {
		t.Fatalf("username = %q", user.Username)
	}
	if _, err := store.GetUserByID(ctx, "usr_missing"); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}
}

func TestDeleteUser(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	user := domain.User{ID: "usr_alice", Username: "alice", Password: "secret"}
	if err := store.SaveUser(ctx, user); err != nil {
		t.Fatal(err)
	}

	if err := store.DeleteUser(ctx, "usr_missing"); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}
	if err := store.DeleteUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := store.FindUserByUsername(ctx, "alice"); ok {
		t.Fatal("deleted user must not be found")
	}
	if _, err := store.GetUserByID(ctx, user.ID); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}
}

func TestProjectLifecycle(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	project := domain.Project{ID: "proj_eng", Name: "engineering"}

	if err := store.SaveProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetProject(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "engineering" {
		t.Fatalf("project name = %q", got.Name)
	}
	projects, err := store.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 {
		t.Fatalf("projects = %d, want 2", len(projects))
	}

	if err := store.DeleteProject(ctx, "proj_missing"); !errors.Is(err, ports.ErrProjectRecordNotFound) {
		t.Fatalf("error = %v, want ErrProjectRecordNotFound", err)
	}
	if _, err := store.GetProject(ctx, "proj_missing"); !errors.Is(err, ports.ErrProjectRecordNotFound) {
		t.Fatalf("error = %v, want ErrProjectRecordNotFound", err)
	}
	if err := store.DeleteProject(ctx, project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetProject(ctx, project.ID); !errors.Is(err, ports.ErrProjectRecordNotFound) {
		t.Fatalf("error = %v, want ErrProjectRecordNotFound", err)
	}
}

func TestDeleteProjectRemovesBootstrapData(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	admin := findUser(t, store, "admin")

	if err := store.DeleteProject(ctx, "proj_admin"); err != nil {
		t.Fatal(err)
	}
	_, data, ok := store.FindUserByUsername(ctx, admin.Username)
	if !ok {
		t.Fatal("admin user disappeared")
	}
	if _, ok := data.Projects["proj_admin"]; ok {
		t.Fatal("project still present in bootstrap data")
	}
	if _, ok := data.UserRolesByProject["proj_admin"]; ok {
		t.Fatal("project roles still present in bootstrap data")
	}
}

func TestAssignProjectRole(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	user := domain.User{ID: "usr_bob", Username: "bob", Password: "secret"}
	if err := store.SaveUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	project := domain.Project{ID: "proj_ops", Name: "ops"}
	if err := store.SaveProject(ctx, project); err != nil {
		t.Fatal(err)
	}

	assignment := domain.ProjectRoleAssignment{UserID: user.ID, ProjectID: project.ID, Role: authn.RoleMember}
	if err := store.AssignProjectRole(ctx, assignment); err != nil {
		t.Fatal(err)
	}
	if err := store.AssignProjectRole(ctx, assignment); err != nil {
		t.Fatal(err)
	}

	_, data, ok := store.FindUserByUsername(ctx, user.Username)
	if !ok {
		t.Fatal("user not found")
	}
	roles := data.UserRolesByProject[project.ID]
	if len(roles) != 1 || roles[0] != authn.RoleMember {
		t.Fatalf("roles = %#v, want [member]", roles)
	}
	if _, ok := data.Projects[project.ID]; !ok {
		t.Fatal("assigned project missing from bootstrap data")
	}

	unknown := domain.ProjectRoleAssignment{UserID: "usr_missing", ProjectID: project.ID, Role: authn.RoleReader}
	if err := store.AssignProjectRole(ctx, unknown); !errors.Is(err, ports.ErrUserRecordNotFound) {
		t.Fatalf("error = %v, want ErrUserRecordNotFound", err)
	}
}

func TestTokenRoundTrip(t *testing.T) {
	store := NewStore()
	ctx := context.Background()
	expires := time.Now().UTC().Add(time.Hour)
	record := domain.TokenRecord{Token: authn.Token{Value: "tok_1", ExpiresAt: expires}}

	if err := store.SaveToken(ctx, record); err != nil {
		t.Fatal(err)
	}
	got, ok := store.FindToken(ctx, "tok_1")
	if !ok {
		t.Fatal("token not found")
	}
	if !got.Token.ExpiresAt.Equal(expires) {
		t.Fatalf("expires at = %v, want %v", got.Token.ExpiresAt, expires)
	}
	if _, ok := store.FindToken(ctx, "tok_missing"); ok {
		t.Fatal("unknown token must not be found")
	}
}
