package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeviceInfoLoopbackOnly(t *testing.T) {
	t.Setenv("FLASHCLI_LICENSE_CODE", "")
	s := &Server{DeviceID: "flc_test", LicenseCode: "FH-LOCAL-0001"}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/device-info", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	s.deviceInfo(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["device_id"] != "flc_test" {
		t.Fatalf("device_id = %v", body["device_id"])
	}
	if body["device_id_source"] != "configured" || body["device_id_origin"] != "configured" {
		t.Fatalf("device_id source/origin = %v / %v", body["device_id_source"], body["device_id_origin"])
	}
	if body["gpu_model"] == "" || body["gpu_model"] == nil {
		t.Fatalf("gpu_model = %v", body["gpu_model"])
	}
	report, ok := body["flashhub_report"].(map[string]any)
	if !ok {
		t.Fatalf("flashhub_report = %v", body["flashhub_report"])
	}
	if report["gpu_model"] == "" || report["gpu_model"] == nil {
		t.Fatalf("flashhub_report.gpu_model = %v", report["gpu_model"])
	}
	if report["device_name"] == "" || report["device_name"] == nil {
		t.Fatalf("flashhub_report.device_name = %v", report["device_name"])
	}
	if report["license_code"] != "FH-LOCAL-0001" {
		t.Fatalf("flashhub_report.license_code = %v", report["license_code"])
	}
}

func TestDeviceInfoRejectsRemoteClients(t *testing.T) {
	s := &Server{DeviceID: "flc_test"}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/device-info", nil)
	req.RemoteAddr = "192.0.2.10:54321"
	rec := httptest.NewRecorder()
	s.deviceInfo(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestLoopbackRequestAcceptsIPv4AndIPv6(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:1", "[::1]:1", "127.0.0.1"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = addr
		if !loopbackRequest(req) {
			t.Fatalf("loopbackRequest(%q) = false", addr)
		}
	}
	for _, addr := range []string{"192.0.2.1:1", "[2001:db8::1]:1", ""} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = addr
		if loopbackRequest(req) {
			t.Fatalf("loopbackRequest(%q) = true", addr)
		}
	}
}
