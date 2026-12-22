package flashhub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aodianyun/flashcli/go/internal/errs"
)

// DefaultWebAPIBase is the public FlashHub web API (catalog, tags, versions).
const DefaultWebAPIBase = "https://flashhub-api.aodianyun.com/api/v1"

// WebAPIBase resolves FLASHCLI_FLASHHUB_WEB_API, deriving it from
// FLASHCLI_FLASHHUB_API (.../repos) when only the repo API is overridden.
func WebAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("FLASHCLI_FLASHHUB_WEB_API")), "/"); v != "" {
		return v
	}
	base := strings.TrimRight(APIBase(), "/")
	if strings.HasSuffix(base, "/repos") {
		return strings.TrimSuffix(base, "/repos")
	}
	return DefaultWebAPIBase
}

// Tag is one public repository category.
type Tag struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	NameCN string `json:"name_cn"`
}

// Version is one repository version.
type Version struct {
	ID            int    `json:"id"`
	Version       string `json:"version"`
	Size          int64  `json:"size"`
	FileCount     int    `json:"file_count"`
	ReleaseStatus string `json:"release_status,omitempty"`
	Status        string `json:"status,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
}

// Repository is one public FlashHub repository/model row.
type Repository struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Organization struct {
		Name        string `json:"name"`
		DisplayName string `json:"display_name"`
	} `json:"organization"`
	ModelName      string     `json:"model_name"`
	ModelNameCount int        `json:"model_name_count,omitempty"`
	Version        string     `json:"version,omitempty"`
	VersionID      int        `json:"version_id,omitempty"`
	VersionCount   int        `json:"version_count"`
	Size           int64      `json:"size,omitempty"`
	FileCount      int        `json:"file_count,omitempty"`
	Downloads      int        `json:"downloads"`
	UpdatedAt      string     `json:"updated_at,omitempty"`
	LatestVersion  string     `json:"latest_version,omitempty"`
	Tags           []Tag      `json:"tags"`
	Versions       []Version  `json:"versions,omitempty"`
	Publishes      []Publish  `json:"publishes,omitempty"`
	Files          []FileInfo `json:"files,omitempty"`
	GPUModels      []GPUModel `json:"gpu_models,omitempty"`
	Platform       *Platform  `json:"platform,omitempty"`
}

// GPUModel is one FlashHub hardware/runtime cell.
type GPUModel struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// Platform is the source registry (ModelScope, HuggingFace, ...).
type Platform struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

// Publish is one repository publishing a model_name.
type Publish struct {
	Name  string `json:"name"`
	Owner string `json:"owner"`
}

// FileInfo is one file in a model detail response.
type FileInfo struct {
	DownloadURL string `json:"download_url"`
	FilePath    string `json:"file_path"`
	FileSize    int64  `json:"file_size"`
	MD5Hash     string `json:"md5_hash,omitempty"`
}

type catalogEnvelope struct {
	Code    *int            `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type repoList struct {
	List           []Repository `json:"list"`
	Total          int          `json:"total"`
	Page           int          `json:"page"`
	PageSize       int          `json:"page_size"`
	OrganizationID int          `json:"organization_id,omitempty"`
}

type versionList struct {
	List     []Version `json:"list"`
	Total    int       `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"page_size"`
}

// ListTags returns the public repository categories.
func (c *Client) ListTags(ctx context.Context) ([]Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var tags []Tag
	if err := c.catalogGet(ctx, WebAPIBase()+"/tags", &tags); err != nil {
		return nil, err
	}
	if tags == nil {
		tags = []Tag{}
	}
	return tags, nil
}

// ListModels searches the catalog, optionally filtered by device. An unbound
// device (organization_id 0) is an empty result, not a public fallback: the
// caller asked for this device's models. A blank deviceID explicitly asks for
// the public catalog (CLI/no-device callers).
func (c *Client) ListModels(ctx context.Context, deviceID, search string, tagID int, sort string, page, pageSize int) ([]Repository, int, int, error) {
	return c.listModelsOnce(ctx, strings.TrimSpace(deviceID), search, tagID, sort, page, pageSize)
}

func (c *Client) listModelsOnce(ctx context.Context, deviceID, search string, tagID int, sort string, page, pageSize int) ([]Repository, int, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	u, err := url.Parse(WebAPIBase() + "/models")
	if err != nil {
		return nil, 0, 0, err
	}
	q := u.Query()
	if deviceID = strings.TrimSpace(deviceID); deviceID != "" {
		q.Set("device_id", deviceID)
	}
	if search = strings.TrimSpace(search); search != "" {
		q.Set("search", search)
	}
	if tagID > 0 {
		q.Set("tag_id", strconv.Itoa(tagID))
	}
	if sort != "" {
		q.Set("sort", sort)
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	q.Set("page", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(pageSize))
	u.RawQuery = q.Encode()

	var out repoList
	if err := c.catalogGet(ctx, u.String(), &out); err != nil {
		return nil, 0, 0, err
	}
	if out.List == nil {
		// The API returns "list": null for no matches; keep the JSON contract
		// stable ([] instead of null) for clients.
		out.List = []Repository{}
	}
	for i := range out.List {
		normalizeRepo(&out.List[i])
	}
	return out.List, out.Total, out.OrganizationID, nil
}

// GetModel resolves one model_name to a concrete public repository/version.
// deviceID is optional; when set, FlashHub selects the candidate bundle whose
// GPU/runtime matches that device.
func (c *Client) GetModel(ctx context.Context, namespace, model, version, repo, deviceID string) (Repository, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	base := WebAPIBase() + "/models/" + url.PathEscape(strings.Trim(namespace, "/")) + "/" + url.PathEscape(strings.Trim(model, "/"))
	u, err := url.Parse(base)
	if err != nil {
		return Repository{}, err
	}
	q := u.Query()
	if version = strings.TrimSpace(version); version != "" {
		q.Set("version", version)
	}
	if repo = strings.TrimSpace(repo); repo != "" {
		q.Set("repo", repo)
	}
	if deviceID = strings.TrimSpace(deviceID); deviceID != "" {
		q.Set("device_id", deviceID)
	}
	u.RawQuery = q.Encode()

	var out Repository
	if err := c.catalogGet(ctx, u.String(), &out); err != nil {
		return Repository{}, err
	}
	normalizeRepo(&out)
	return out, nil
}

// DeviceReport is the PUT /devices/{device_id} payload. GPUModel and Hardware
// are optional; FlashHub only accepts hardware as a pair (vendor + model).
// LicenseCode is optional and, when valid, binds the device to the license's
// runtime group ahead of the machine-model and GPU-tag matches.
type DeviceReport struct {
	GPUModel       string
	DeviceName     string
	CLIVersion     string
	LicenseCode    string
	HardwareVendor string
	HardwareModel  string
	HardwareSerial string
}

// Payload returns the JSON body sent to FlashHub for this report. Keeping the
// payload construction here makes the local device-info dialog show exactly
// what the daemon uploads.
func (r DeviceReport) Payload() map[string]any {
	body := map[string]any{}
	if v := strings.TrimSpace(r.GPUModel); v != "" {
		body["gpu_model"] = v
	}
	if v := strings.TrimSpace(r.DeviceName); v != "" {
		body["device_name"] = v
	}
	if v := strings.TrimSpace(r.CLIVersion); v != "" {
		body["cli_version"] = v
	}
	if v := strings.TrimSpace(r.LicenseCode); v != "" {
		body["license_code"] = v
	}
	vendor := strings.TrimSpace(r.HardwareVendor)
	model := strings.TrimSpace(r.HardwareModel)
	if vendor != "" && model != "" {
		hardware := map[string]string{"vendor": vendor, "model": model}
		if serial := strings.TrimSpace(r.HardwareSerial); serial != "" {
			hardware["serial"] = serial
		}
		body["hardware"] = hardware
	}
	return body
}

// PutDevice reports this host to FlashHub. It is idempotent.
func (c *Client) PutDevice(ctx context.Context, deviceID string, report DeviceReport) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	blob, err := json.Marshal(report.Payload())
	if err != nil {
		return err
	}
	rawURL := WebAPIBase() + "/devices/" + url.PathEscape(strings.TrimSpace(deviceID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, rawURL, strings.NewReader(string(blob)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return errs.Wrap("FlashHub request", redactedError{msg: redactDeviceID(err.Error()), err: err})
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("FlashHub %s: HTTP %d", redactDeviceID(rawURL), resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return errors.New(msg)
	}
	var env catalogEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("FlashHub device response is not JSON: %w", err)
	}
	if env.Code != nil && *env.Code != 0 {
		return fmt.Errorf("FlashHub API error (code=%d): %s", *env.Code, env.Message)
	}
	return nil
}

func (c *Client) catalogGet(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return errs.Wrap("FlashHub request", redactedError{msg: redactDeviceID(err.Error()), err: err})
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg := fmt.Sprintf("FlashHub %s: HTTP %d", redactDeviceID(rawURL), resp.StatusCode)
		if hint := errs.HTTPHint(resp.StatusCode); hint != "" {
			msg += ": " + hint
		}
		return errors.New(msg)
	}
	var env catalogEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("FlashHub response is not JSON: %w", err)
	}
	if env.Code != nil && *env.Code != 0 {
		return fmt.Errorf("FlashHub API error (code=%d): %s", *env.Code, env.Message)
	}
	if len(env.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("FlashHub response decode: %w", err)
	}
	return nil
}

// redactedError replaces an error message while preserving its chain.
type redactedError struct {
	msg string
	err error
}

func (e redactedError) Error() string { return e.msg }
func (e redactedError) Unwrap() error { return e.err }

var (
	deviceQueryRe = regexp.MustCompile(`device_id=[^&\s"']+`)
	devicePathRe  = regexp.MustCompile(`/devices/[^/\s"'?]+`)
)

// redactDeviceID removes the internal device id from an outbound URL or an
// error string before it appears in a client-facing error or log. The id is
// sent to FlashHub but must never reach an external surface.
func redactDeviceID(raw string) string {
	raw = deviceQueryRe.ReplaceAllString(raw, "device_id=redacted")
	return devicePathRe.ReplaceAllString(raw, "/devices/redacted")
}

func normalizeRepo(r *Repository) {
	r.Namespace = strings.TrimSpace(r.Namespace)
	if r.Namespace == "" {
		r.Namespace = strings.TrimSpace(r.Organization.Name)
	}
	if r.Namespace == "" {
		r.Namespace = "flashcli-bundle"
	}
	if len(r.Versions) > 0 {
		r.LatestVersion = r.Versions[0].Version
	}
	if r.LatestVersion == "" {
		r.LatestVersion = r.Version
	}
}
