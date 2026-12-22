package flashhub

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestListModelsAndGetModel(t *testing.T) {
	var deviceBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tags":
			fmt.Fprint(w, `{"code":0,"data":[{"id":1,"name":"VLA","name_cn":"VLA"}]}`)
		case "/models":
			if got := r.URL.Query().Get("device_id"); got != "flc_test" {
				t.Errorf("device_id = %q", got)
			}
			if got := r.URL.Query().Get("search"); got != "pi05" {
				t.Errorf("search = %q", got)
			}
			if got := r.URL.Query().Get("tag_id"); got != "1" {
				t.Errorf("tag_id = %q", got)
			}
			if got := r.URL.Query().Get("sort"); got != "updated" {
				t.Errorf("sort = %q", got)
			}
			fmt.Fprint(w, `{"code":0,"data":{"total":1,"page":1,"page_size":20,"organization_id":7,"list":[{"id":5,"name":"pi05_libero","model_name":"lerobot/pi05","version":"1.0.4","version_count":4,"downloads":9,"organization":{"name":"flashcli-bundle"}}]}}`)
		case "/models/Qwen/Qwen2.5-7B":
			if got := r.URL.Query().Get("version"); got != "1.0.5" {
				t.Errorf("version = %q", got)
			}
			if got := r.URL.Query().Get("repo"); got != "xym/qwen" {
				t.Errorf("repo = %q", got)
			}
			if got := r.URL.Query().Get("device_id"); got != "flc_test" {
				t.Errorf("device_id = %q", got)
			}
			fmt.Fprint(w, `{"code":0,"data":{"id":9,"name":"qwen3_asr","model_name":"Qwen/Qwen2.5-7B","version":"1.0.5","version_id":11,"version_count":2,"size":12,"file_count":2,"organization":{"name":"xym"},"publishes":[{"owner":"xym","name":"qwen3_asr"}],"files":[{"file_path":"flashcli-bundle.json","file_size":12,"download_url":"http://cdn/x"}]}}`)
		case "/devices/flc_test":
			if r.Method != http.MethodPut {
				t.Errorf("method = %s", r.Method)
			}
			blob, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(blob, &deviceBody); err != nil {
				t.Fatal(err)
			}
			fmt.Fprint(w, `{"code":0,"data":{"device_id":"flc_test","organization_id":7,"bind_source":"gpu"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	ctx := context.Background()
	c := NewClient()
	tags, err := c.ListTags(ctx)
	if err != nil || len(tags) != 1 || tags[0].Name != "VLA" {
		t.Fatalf("tags=%+v err=%v", tags, err)
	}
	repos, total, orgID, err := c.ListModels(ctx, "flc_test", "pi05", 1, "updated", 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(repos) != 1 || orgID != 7 {
		t.Fatalf("repos=%+v total=%d org=%d", repos, total, orgID)
	}
	if repos[0].Namespace != "flashcli-bundle" || repos[0].Name != "pi05_libero" || repos[0].LatestVersion != "1.0.4" {
		t.Fatalf("repo = %+v", repos[0])
	}

	repo, err := c.GetModel(ctx, "Qwen", "Qwen2.5-7B", "1.0.5", "xym/qwen", "flc_test")
	if err != nil {
		t.Fatal(err)
	}
	if repo.Version != "1.0.5" || repo.Organization.Name != "xym" || len(repo.Publishes) != 1 || len(repo.Files) != 1 {
		t.Fatalf("detail = %+v", repo)
	}

	if err := c.PutDevice(ctx, "flc_test", DeviceReport{
		GPUModel:       "sm89-cu130-linux-x86_64",
		DeviceName:     "host",
		CLIVersion:     "1.2.3",
		LicenseCode:    "FH-TEST-0001",
		HardwareVendor: "ASUSTeK COMPUTER INC.",
		HardwareModel:  "ESC4000A-E10",
		HardwareSerial: "SRV-ASUS-9001",
	}); err != nil {
		t.Fatal(err)
	}
	if deviceBody["gpu_model"] != "sm89-cu130-linux-x86_64" || deviceBody["device_name"] != "host" || deviceBody["cli_version"] != "1.2.3" || deviceBody["license_code"] != "FH-TEST-0001" {
		t.Fatalf("device body = %+v", deviceBody)
	}
	hardware, _ := deviceBody["hardware"].(map[string]any)
	if hardware["vendor"] != "ASUSTeK COMPUTER INC." || hardware["model"] != "ESC4000A-E10" || hardware["serial"] != "SRV-ASUS-9001" {
		t.Fatalf("hardware body = %+v", deviceBody["hardware"])
	}
}

func TestListModelsEmptyAndNoDevice(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			if got := r.URL.Query().Get("device_id"); got != "" {
				t.Errorf("device_id should be absent, got %q", got)
			}
			fmt.Fprint(w, `{"code":0,"message":"success","data":{"list":null,"total":0,"page":1,"page_size":20}}`)
		case "/tags":
			fmt.Fprint(w, `{"code":0,"data":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	ctx := context.Background()
	c := NewClient()
	repos, total, orgID, err := c.ListModels(ctx, "", "spark_x26_1p7b", 1, "updated", 1, 20)
	if err != nil {
		t.Fatalf("empty result must not be an error: %v", err)
	}
	if repos == nil {
		t.Fatal("empty result must be an empty slice, not nil (JSON null)")
	}
	if total != 0 || len(repos) != 0 || orgID != 0 {
		t.Fatalf("repos=%d total=%d org=%d", len(repos), total, orgID)
	}
	tags, err := c.ListTags(ctx)
	if err != nil || tags == nil {
		t.Fatalf("tags=%v err=%v", tags, err)
	}
}

func TestListModelsDoesNotFallBackForUnboundDevice(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		calls = append(calls, r.URL.RawQuery)
		fmt.Fprint(w, `{"code":0,"data":{"total":0,"page":1,"page_size":20,"organization_id":0,"list":[]}}`)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)

	repos, total, orgID, err := NewClient().ListModels(context.Background(), "flc_unbound", "", 0, "", 1, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || !strings.Contains(calls[0], "device_id=flc_unbound") {
		t.Fatalf("calls = %v", calls)
	}
	if total != 0 || orgID != 0 || len(repos) != 0 {
		t.Fatalf("repos=%+v total=%d org=%d", repos, total, orgID)
	}
}

func TestDeviceIDRedactedFromErrors(t *testing.T) {
	got := redactDeviceID("GET http://hub/api/v1/models/a/b?device_id=flc_secret failed")
	if strings.Contains(got, "flc_secret") || !strings.Contains(got, "device_id=redacted") {
		t.Fatalf("query redaction = %q", got)
	}
	got = redactDeviceID("PUT http://hub/api/v1/devices/flc_secret: HTTP 500")
	if strings.Contains(got, "flc_secret") || !strings.Contains(got, "/devices/redacted") {
		t.Fatalf("path redaction = %q", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)
	if _, err := NewClient().GetModel(context.Background(), "a", "b", "", "", "flc_secret"); err == nil || strings.Contains(err.Error(), "flc_secret") {
		t.Fatalf("catalog error leaked device id: %v", err)
	}
	if err := NewClient().PutDevice(context.Background(), "flc_secret", DeviceReport{GPUModel: "sm89"}); err == nil || strings.Contains(err.Error(), "flc_secret") {
		t.Fatalf("device error leaked device id: %v", err)
	}
}

func TestDeviceReportPayload(t *testing.T) {
	report := DeviceReport{
		GPUModel: "sm89-cu130-linux-x86_64", DeviceName: "host", CLIVersion: "1.1.2",
		LicenseCode:    "  FH-LICENSE-0001  ",
		HardwareVendor: "ASUS", HardwareModel: "System Product Name", HardwareSerial: "serial",
	}
	body := report.Payload()
	if body["gpu_model"] != report.GPUModel || body["device_name"] != "host" || body["cli_version"] != "1.1.2" {
		t.Fatalf("payload = %v", body)
	}
	if body["license_code"] != "FH-LICENSE-0001" {
		t.Fatalf("license_code = %v", body["license_code"])
	}
	if _, ok := body["license"]; ok {
		t.Fatalf("legacy license field must not be sent: %v", body)
	}
	hardware, ok := body["hardware"].(map[string]string)
	if !ok || hardware["vendor"] != "ASUS" || hardware["model"] != "System Product Name" || hardware["serial"] != "serial" {
		t.Fatalf("hardware = %v", body["hardware"])
	}
	// Vendor/model are optional as a pair; a lone vendor must not be uploaded.
	lone := DeviceReport{HardwareVendor: "ASUS"}
	if _, ok := lone.Payload()["hardware"]; ok {
		t.Fatalf("lone hardware vendor was uploaded: %v", lone.Payload())
	}
	if _, ok := (DeviceReport{LicenseCode: "   "}).Payload()["license_code"]; ok {
		t.Fatal("blank license_code was uploaded")
	}
}

func TestCatalogAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"code":500,"message":"boom"}`)
	}))
	defer srv.Close()
	t.Setenv("FLASHCLI_FLASHHUB_WEB_API", srv.URL)
	if _, _, _, err := NewClient().ListModels(context.Background(), "", "", 0, "", 1, 5); err == nil {
		t.Fatal("expected error")
	}
	if _, err := NewClient().GetModel(context.Background(), "a", "b", "", "", ""); err == nil {
		t.Fatal("expected detail error")
	}
	if err := NewClient().PutDevice(context.Background(), "flc_test", DeviceReport{GPUModel: "sm89", DeviceName: "host", CLIVersion: "1"}); err == nil {
		t.Fatal("expected device error")
	}
}
