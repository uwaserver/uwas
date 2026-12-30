package dnsmanager

import (
	"encoding/json"
	"testing"
)

func TestValueEdgeF73871(t *testing.T) {

	rec := Record{Type: "MX", Content: "20 mail.example.test.", Priority: 10}
	if mxValue(rec) != rec.Content {
		t.Fatal("control")
	}
	t.Log("CONTROL OK")
	rec.Content = "20\tmail.example.test."
	got := mxValue(rec)
	t.Logf("EXPECTED: %q ACTUAL: %q", rec.Content, got)
	if got != rec.Content {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
func TestValueEdgeF73872(t *testing.T) {

	d, ok := parseCAA("0 issue \"ca.example\"")
	if !ok || d.Value != "ca.example" {
		t.Fatal("control", d, ok)
	}
	t.Log("CONTROL OK")
	b, err := json.Marshal(cfRecordBody(Record{Type: "CAA", Content: "0 issue \"\""}))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	data, ok := got["data"].(map[string]any)
	t.Log("EXPECTED: data.value empty string present ACTUAL:", string(b))
	if !ok || data["value"] != "" {
		t.Fatal("PROBLEM CONFIRMED")
	}
	t.Log("PROBLEM NOT REPRODUCED")
}
