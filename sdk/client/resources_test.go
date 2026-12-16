package orion

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestResourceCreateSendsIdempotencyKey(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusAccepted, fixtureResourceEnvelope))
	c := newClient(t, srv, Config{Token: "t"})

	spec := json.RawMessage(`{"size":1}`)
	resource, err := c.Resources.Create(CreateResourceRequest{
		Kind:           "orion.io/test.widget",
		Version:        "v1",
		ProviderID:     "prov-1",
		ProjectID:      "proj-1",
		Spec:           spec,
		IdempotencyKey: "idem-create-1",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if resource.ID != "res-1" || resource.State != "AVAILABLE" || resource.Kind != "orion.io/test.widget" {
		t.Fatalf("unexpected resource: %+v", resource)
	}
	if resource.Generation != 2 || resource.ProjectID != "proj-1" {
		t.Fatalf("unexpected resource fields: %+v", resource)
	}

	got := rec.at(t, 0)
	if got.Method != http.MethodPost || got.Path != "/v1/resources" {
		t.Fatalf("request = %s %s, want POST /v1/resources", got.Method, got.Path)
	}
	if h := got.Header.Get("Idempotency-Key"); h != "idem-create-1" {
		t.Fatalf("Idempotency-Key = %q, want idem-create-1", h)
	}
	if h := got.Header.Get("Content-Type"); h != "application/json" {
		t.Fatalf("Content-Type = %q", h)
	}

	body := decodeMap(t, got.Body)
	for _, key := range []string{"kind", "version", "providerId", "projectId", "spec"} {
		if _, ok := body[key]; !ok {
			t.Fatalf("body is missing %q: %s", key, got.Body)
		}
	}
	if body["kind"] != "orion.io/test.widget" || body["providerId"] != "prov-1" {
		t.Fatalf("unexpected body: %s", got.Body)
	}
	// The idempotency key must never leak into the JSON body.
	if _, ok := body["idempotencyKey"]; ok {
		t.Fatalf("idempotency key leaked into the body: %s", got.Body)
	}
}

func TestResourceCreateWithoutIdempotencyKey(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusAccepted, fixtureResourceEnvelope))
	c := newClient(t, srv, Config{})

	if _, err := c.Resources.Create(CreateResourceRequest{Kind: "orion.io/test.widget", ProviderID: "prov-1"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if h := rec.last(t).Header.Get("Idempotency-Key"); h != "" {
		t.Fatalf("Idempotency-Key = %q, want empty", h)
	}
}

func TestResourceGetListUpdateDelete(t *testing.T) {
	var rec recorder
	listBody := `{"resources":[` + fixtureResource + `]}`
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/resources/res-1":
			return http.StatusOK, fixtureResourceEnvelope
		case req.Method == http.MethodGet && req.URL.Path == "/v1/resources":
			return http.StatusOK, listBody
		case req.Method == http.MethodPatch && req.URL.Path == "/v1/resources/res-1":
			return http.StatusAccepted, fixtureResourceEnvelope
		case req.Method == http.MethodDelete && req.URL.Path == "/v1/resources/res-1":
			return http.StatusAccepted, `{"resourceId":"res-1"}`
		}
		return http.StatusNotFound, `{"error":{"code":"not_found","message":"unexpected route"}}`
	})
	c := newClient(t, srv, Config{})

	resource, err := c.Resources.Get("res-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resource.ID != "res-1" || resource.TenantID != "proj-1" {
		t.Fatalf("unexpected resource: %+v", resource)
	}

	items, err := c.Resources.List("orion.io/test.widget", "proj-1")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 1 || items[0].ID != "res-1" {
		t.Fatalf("unexpected list: %+v", items)
	}

	updated, err := c.Resources.Update("res-1", json.RawMessage(`{"size":2}`))
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.ID != "res-1" {
		t.Fatalf("unexpected updated resource: %+v", updated)
	}

	if err := c.Resources.Delete("res-1"); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	reqs := rec.all()
	if len(reqs) != 4 {
		t.Fatalf("recorded %d requests, want 4", len(reqs))
	}
	want := []struct {
		method string
		path   string
		query  string
	}{
		{http.MethodGet, "/v1/resources/res-1", ""},
		{http.MethodGet, "/v1/resources", "kind=orion.io%2Ftest.widget&projectId=proj-1"},
		{http.MethodPatch, "/v1/resources/res-1", ""},
		{http.MethodDelete, "/v1/resources/res-1", ""},
	}
	for i, w := range want {
		if reqs[i].Method != w.method || reqs[i].Path != w.path || reqs[i].Query != w.query {
			t.Fatalf("request %d = %s %s?%s, want %s %s?%s",
				i, reqs[i].Method, reqs[i].Path, reqs[i].Query, w.method, w.path, w.query)
		}
	}
	patchBody := decodeMap(t, reqs[2].Body)
	if _, ok := patchBody["spec"]; !ok {
		t.Fatalf("PATCH body missing spec: %s", reqs[2].Body)
	}
}

func TestResourceListWithoutFilters(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"resources":[]}`))
	c := newClient(t, srv, Config{})

	items, err := c.Resources.List("", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("unexpected items: %+v", items)
	}
	if q := rec.last(t).Query; q != "" {
		t.Fatalf("query = %q, want empty", q)
	}
}

func TestResourceAction(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusAccepted, `{"started":true}`))
	c := newClient(t, srv, Config{})

	started, err := c.Resources.Action("res-1", "resize", json.RawMessage(`{"size":3}`), "idem-act-1")
	if err != nil {
		t.Fatalf("Action: %v", err)
	}
	if !started {
		t.Fatal("started = false, want true")
	}

	got := rec.last(t)
	if got.Method != http.MethodPost || got.Path != "/v1/resources/res-1/actions/resize" {
		t.Fatalf("request = %s %s", got.Method, got.Path)
	}
	if h := got.Header.Get("Idempotency-Key"); h != "idem-act-1" {
		t.Fatalf("Idempotency-Key = %q", h)
	}
	body := decodeMap(t, got.Body)
	spec, ok := body["spec"].(map[string]any)
	if !ok || spec["size"] != float64(3) {
		t.Fatalf("unexpected body: %s", got.Body)
	}
}

func TestResourceActionWithoutSpec(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusAccepted, `{"started":true}`))
	c := newClient(t, srv, Config{})

	if _, err := c.Resources.Action("res-1", "restart", nil, ""); err != nil {
		t.Fatalf("Action: %v", err)
	}
	got := rec.last(t)
	if got.Body != "" {
		t.Fatalf("body = %q, want empty", got.Body)
	}
	if h := got.Header.Get("Idempotency-Key"); h != "" {
		t.Fatalf("Idempotency-Key = %q, want empty", h)
	}
}

func TestOperationsListByResource(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusOK, `{"operations":[`+fixtureOperation+`]}`))
	c := newClient(t, srv, Config{})

	ops, err := c.Operations.ListByResource("res-1")
	if err != nil {
		t.Fatalf("ListByResource: %v", err)
	}
	if len(ops) != 1 || ops[0].OperationID != "op-1" || ops[0].State != "SUCCEEDED" {
		t.Fatalf("unexpected operations: %+v", ops)
	}
	got := rec.last(t)
	if got.Method != http.MethodGet || got.Path != "/v1/operations" || got.Query != "resourceId=res-1" {
		t.Fatalf("request = %s %s?%s, want GET /v1/operations?resourceId=res-1", got.Method, got.Path, got.Query)
	}

	if _, err := c.Operations.ListByResource(""); err == nil {
		t.Fatal("ListByResource with empty resourceID succeeded, want error")
	}
	if n := rec.count(); n != 1 {
		t.Fatalf("empty resourceID sent %d extra requests, want 0", n-1)
	}
}

func TestOperationsGetAndCancel(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, func(_ int, req *http.Request, _ string) (int, string) {
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v1/operations/op-1":
			return http.StatusOK, `{"operation":` + fixtureOperation + `}`
		case req.Method == http.MethodPost && req.URL.Path == "/v1/operations/op-1/cancel":
			return http.StatusConflict, `{"error":{"code":"invalid_state","message":"cannot cancel completed operation"}}`
		}
		return http.StatusNotFound, `{"error":{"code":"not_found","message":"no such operation"}}`
	})
	c := newClient(t, srv, Config{})

	operation, err := c.Operations.Get("op-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if operation.OperationID != "op-1" || operation.State != "SUCCEEDED" || operation.Resource != "res-1" {
		t.Fatalf("unexpected operation: %+v", operation)
	}

	_, err = c.Operations.Cancel("op-1")
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("Cancel error = %v, want *APIError", err)
	}
	if !apiErr.IsConflict() || apiErr.Code != "invalid_state" {
		t.Fatalf("unexpected APIError: %+v", apiErr)
	}
	if !IsInvalidState(err) {
		t.Fatal("IsInvalidState = false")
	}

	reqs := rec.all()
	if len(reqs) != 2 {
		t.Fatalf("recorded %d requests, want 2", len(reqs))
	}
	if reqs[1].Method != http.MethodPost || reqs[1].Path != "/v1/operations/op-1/cancel" {
		t.Fatalf("cancel request = %s %s", reqs[1].Method, reqs[1].Path)
	}
}

func TestOperationsGetNotFound(t *testing.T) {
	var rec recorder
	srv := stub(t, &rec, always(http.StatusNotFound, `{"error":{"code":"not_found","message":"operation not found"}}`))
	c := newClient(t, srv, Config{})

	_, err := c.Operations.Get("unknown")
	apiErr, ok := AsAPIError(err)
	if !ok || !apiErr.IsNotFound() || apiErr.Code != "not_found" {
		t.Fatalf("error = %v, want 404 not_found", err)
	}
}
