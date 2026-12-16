package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMarshal(t *testing.T) {
	got := marshal(map[string]interface{}{"id": "vm-1", "vcpu": 2})
	var decoded map[string]interface{}
	if err := json.Unmarshal(got, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["id"] != "vm-1" || decoded["vcpu"] != float64(2) {
		t.Fatalf("decoded = %+v", decoded)
	}

	if got := marshal(make(chan int)); got != nil {
		t.Fatalf("unsupported value = %q, want nil", got)
	}
}

func TestDecode(t *testing.T) {
	type payload struct {
		Name  string `json:"name"`
		VCPUs int    `json:"vcpu"`
	}

	var got payload
	if err := decode([]byte(`{"name":"vm-1","vcpu":4}`), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := payload{Name: "vm-1", VCPUs: 4}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %+v, want %+v", got, want)
	}

	if err := decode([]byte("{"), &got); err == nil {
		t.Fatal("expected decode error")
	}
}
