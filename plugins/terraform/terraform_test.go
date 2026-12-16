package terraform

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestJSONEncodesValue(t *testing.T) {
	encoded := JSON(map[string]interface{}{"name": "network", "deleted": true})
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("JSON returned invalid JSON %q: %v", encoded, err)
	}
	if decoded["name"] != "network" || decoded["deleted"] != true {
		t.Errorf("decoded = %v", decoded)
	}
}

func TestJSONFallsBackToEmptyObject(t *testing.T) {
	if got := string(JSON(make(chan int))); got != "{}" {
		t.Errorf("JSON of an unencodable value = %q, want {}", got)
	}
}

func TestWorkflowOKEncodesResult(t *testing.T) {
	resp := WorkflowOK(map[string]string{"planId": "plan-1"})
	if !resp.Success {
		t.Fatal("WorkflowOK returned a failed response")
	}
	if resp.Error != nil {
		t.Errorf("WorkflowOK carries error %+v", resp.Error)
	}
	var decoded map[string]string
	if err := json.Unmarshal(resp.Result, &decoded); err != nil {
		t.Fatalf("result %q: %v", resp.Result, err)
	}
	if decoded["planId"] != "plan-1" {
		t.Errorf("result = %v", decoded)
	}
}

func TestWorkflowErrorCarriesWorkflowCode(t *testing.T) {
	resp := WorkflowError("PLAN_NOT_APPROVED", errors.New("plan plan-1 is PENDING"))
	if resp.Success {
		t.Fatal("WorkflowError returned a successful response")
	}
	if resp.Error == nil {
		t.Fatal("WorkflowError returned no error object")
	}
	if resp.Error.Code != "PLAN_NOT_APPROVED" {
		t.Errorf("code = %q", resp.Error.Code)
	}
	if resp.Error.Message != "plan plan-1 is PENDING" {
		t.Errorf("message = %q", resp.Error.Message)
	}
	if resp.Result != nil {
		t.Errorf("failed response carries result %q", resp.Result)
	}
}
