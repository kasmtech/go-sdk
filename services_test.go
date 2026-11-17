package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newTestClientAuth(t *testing.T, src TokenSource, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, BearerAuth{Source: src}, WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

const zoneRow = `{"zone_id":"6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11","zone_name":"%s",
  "load_strategy":"least_kasms","num_sessions":3,"available_cores":8,"available_gpus":0,"available_memory":16,
  "allow_origin_domain":"","prioritize_static_agents":false,"search_alternate_zones":true,"upstream_auth_address":"$request_host$",
  "proxy_connections":true,"proxy_hostname":"","proxy_path":"","proxy_port":443,"proxy_rdp_client_connections":false,
  "proxy_rdp_hostname":"","proxy_rdp_port":3389,"verify_rdp_client_ip":false,"enable_rdp_direct_login":false,
  "enable_rdp_https_gw":false,"enable_rdp_https_gw_dlp":false,"labels":["a"],
  "managers":[{"manager_id":"1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21","manager_hostname":"mgr1"}]}`

func zone(name string) string { return strings.Replace(zoneRow, "%s", name, 1) }

func TestZonesList(t *testing.T) {
	var gotAuth, gotPath, gotQuery string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		reply(w, 200, `{"data":[`+zone("default")+`],"page":1,"page_size":50,"total":1}`)
	})
	page, err := c.Admin.Infrastructure.Zones.List(context.Background(), &AdminInfrastructureZonesListParams{
		PageSize: ptr(50), SortBy: ptr(AdminInfrastructureZonesListParamsSortByZoneName), SortDirection: ptr(AdminInfrastructureZonesListParamsSortDirectionDesc),
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Basic azpz" { // base64("k:s")
		t.Errorf("auth header = %q", gotAuth)
	}
	if gotPath != "/api/admin/infrastructure/zones" {
		t.Errorf("path = %q", gotPath)
	}
	if gotQuery != "page_size=50&sort_by=zone_name&sort_direction=desc" {
		t.Errorf("query = %q", gotQuery)
	}
	if len(page.Data) != 1 || page.Data[0].ZoneName != "default" || page.Data[0].NumSessions != 3 || (*page.Data[0].Managers)[0].ManagerHostname != "mgr1" {
		t.Errorf("zones = %+v", page.Data)
	}
	if page.Total != 1 {
		t.Errorf("page = %+v", page)
	}
}

func TestAllWalksEveryPage(t *testing.T) {
	var pages []int
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		pages = append(pages, page)
		switch page {
		case 0:
			reply(w, 200, `{"data":[`+zone("a")+`,`+zone("b")+`],"page":0,"page_size":2,"total":3}`)
		default:
			reply(w, 200, `{"data":[`+zone("c")+`],"page":1,"page_size":2,"total":3}`)
		}
	})
	var names []string
	for z, err := range c.Admin.Infrastructure.Zones.All(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, z.ZoneName)
	}
	if strings.Join(names, ",") != "a,b,c" || len(pages) != 2 || pages[0] != 0 || pages[1] != 1 {
		t.Errorf("names %v from pages %v", names, pages)
	}
}

func TestAllStopsAtAnError(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			reply(w, 200, `{"data":[`+zone("a")+`],"page":0,"page_size":1,"total":5}`)
			return
		}
		reply(w, 500, `{}`)
	})
	var got []error
	for _, err := range c.Admin.Infrastructure.Zones.All(context.Background(), nil) {
		got = append(got, err)
	}
	if len(got) != 2 || got[0] != nil || !errors.Is(got[1], ErrServer) || calls != 2 {
		t.Errorf("errors %v after %d calls", got, calls)
	}
}

func TestProblemJSONBecomesError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"type":"about:blank","title":"Forbidden","status":403,"detail":"developer_api not licensed"}`))
	})
	_, err := c.Admin.Infrastructure.Zones.List(context.Background(), nil)
	if !errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if want := "admin.infrastructure.zones.list: 403 Forbidden: developer_api not licensed"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

func TestValidationErrorIsReported(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusUnprocessableEntity, `{"detail":[{"loc":["query","page_size"],"msg":"must be <= 500","type":"value_error"}]}`)
	})
	_, err := c.Admin.Infrastructure.Zones.List(context.Background(), &AdminInfrastructureZonesListParams{PageSize: ptr(999)})
	if !errors.Is(err, ErrValidation) || errors.Is(err, ErrBadRequest) {
		t.Fatalf("expected validation error, got %v", err)
	}
	if want := "admin.infrastructure.zones.list: 422 Unprocessable Entity\n  - query.page_size: must be <= 500"; err.Error() != want {
		t.Errorf("error = %q", err.Error())
	}
}

func TestNullableFieldsKeepUnsetNullAndValueApart(t *testing.T) {
	var sent map[string]json.RawMessage
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		reply(w, 200, `{"group_id":"6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11","name":"renamed","description":null,
		  "group_mappings":[],"group_metadata":{},"is_system":false,"priority":1}`)
	})
	id := uuid.MustParse("6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11")
	_, err := c.Admin.Identity.Groups.Update(context.Background(), id, UpdateGroupRequest{
		Name: ptr("renamed"), Description: Null[string](),
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(sent["name"]) != `"renamed"` || string(sent["description"]) != "null" {
		t.Errorf("sent %s", sent)
	}
	if _, set := sent["priority"]; set || len(sent) != 2 {
		t.Errorf("an unset field was sent: %s", sent)
	}
}

func TestNullableRepliesDecodeAllThreeStates(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21"):
			reply(w, 200, `{"file_map_id":"1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21","name":"m","destination":"/d","description":null}`)
		default:
			reply(w, 200, `{"file_map_id":"6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11","name":"m","destination":"/d","description":"motd"}`)
		}
	})
	ctx := context.Background()
	null, err := c.Admin.Catalog.FileMappings.Get(ctx, uuid.MustParse("1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21"))
	if err != nil {
		t.Fatal(err)
	}
	set, err := c.Admin.Catalog.FileMappings.Get(ctx, uuid.MustParse("6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11"))
	if err != nil {
		t.Fatal(err)
	}
	if !null.Description.IsNull() || set.Description.MustGet() != "motd" || set.GroupId.IsSpecified() {
		t.Errorf("null %v, set %v, group %v", null.Description, set.Description, set.GroupId)
	}
}

func TestDeleteAndPathParameters(t *testing.T) {
	id := uuid.MustParse("6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11")
	var method, path string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})
	if err := c.Admin.Infrastructure.Zones.Delete(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodDelete || path != "/api/admin/infrastructure/zones/"+id.String() {
		t.Errorf("%s %s", method, path)
	}
}

func TestSuccessThatIsNotJSONIsAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>gateway</html>")
	})
	page, err := c.Admin.Infrastructure.Zones.List(context.Background(), nil)
	if err == nil || page != nil || !strings.Contains(err.Error(), `not the JSON the spec declares (Content-Type "text/html")`) {
		t.Errorf("page %v, err %v", page, err)
	}
}

func TestSliceReplyIsReturnedAsIs(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, `[{"api_id":"6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11","group_permission_id":"1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21",
		  "permission_description":"","permission_id":10,"permission_name":"ZONES_VIEW"}]`)
	})
	grants, err := c.Admin.Identity.APIConfigs.Permissions.List(context.Background(), uuid.New())
	if err != nil || len(grants) != 1 || grants[0].PermissionName != "ZONES_VIEW" {
		t.Errorf("grants %+v, err %v", grants, err)
	}
}

func TestMultipartUpload(t *testing.T) {
	var fields map[string]string
	var file, filename string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		fields = map[string]string{}
		for k, v := range r.MultipartForm.Value {
			fields[k] = v[0]
		}
		f, h, err := r.FormFile("file")
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(f)
		file, filename = string(data), h.Filename
		reply(w, 200, `{"file_map_id":"6c2f3f6e-9a4e-4d7c-8c6c-2b1f0d2a9e11","name":"motd","destination":"/home/kasm-user/motd.txt"}`)
	})
	var content File
	content.InitFromBytes([]byte("hi"), "motd.txt")
	exec := true
	group := uuid.MustParse("1f4b4d2e-3c5a-4e6f-9a8b-7c6d5e4f3a21")
	_, err := c.Admin.Catalog.FileMappings.Uploads.Create(context.Background(), FileMappingUpload{
		Name: "motd", Destination: "/home/kasm-user/motd.txt", File: content, IsExecutable: &exec, GroupId: Value(group),
	})
	if err != nil {
		t.Fatal(err)
	}
	if file != "hi" || filename != "motd.txt" {
		t.Errorf("file %q named %q", file, filename)
	}
	if fields["name"] != "motd" || fields["is_executable"] != "true" || fields["group_id"] != group.String() {
		t.Errorf("fields = %v", fields)
	}
	for _, unset := range []string{"description", "image_id"} {
		if _, set := fields[unset]; set {
			t.Errorf("unset field %s was sent: %v", unset, fields)
		}
	}

	_, err = c.Admin.Catalog.FileMappings.Uploads.Create(context.Background(), FileMappingUpload{
		Name: "motd", Destination: "/d", File: content, ImageId: Null[uuid.UUID](),
	})
	if err == nil || !strings.Contains(err.Error(), "image_id: a multipart form cannot send null") {
		t.Errorf("null in a form: %v", err)
	}
}

func TestNewRequiresAuth(t *testing.T) {
	if _, err := New("https://kasm.example.com", nil); err == nil {
		t.Error("expected error for nil authenticator")
	}
	if _, err := New("", APIKeyAuth{}); err == nil {
		t.Error("expected error for empty base URL")
	}
}

func TestMalformedErrorBodiesKeepTheirStatus(t *testing.T) {
	for _, tc := range []struct {
		status int
		ct     string
		body   string
		want   error
	}{
		{401, "application/problem+json", `{"title":"Unauth`, ErrUnauthenticated},
		{422, "application/json", `{"detail":"not a list"}`, ErrValidation},
		{404, "application/problem+json", ``, ErrNotFound},
	} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", tc.ct)
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		})
		_, err := c.Admin.Infrastructure.Zones.List(context.Background(), nil)
		var de *Error
		if !errors.As(err, &de) || de.Status != tc.status || !errors.Is(err, tc.want) {
			t.Errorf("%d %q: err = %v", tc.status, tc.body, err)
		}
	}
}

func TestNullReplyIsAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, "null") })
	grants, err := c.Admin.Identity.Groups.Permissions.List(context.Background(), uuid.New())
	if err == nil || grants != nil || !strings.Contains(err.Error(), "reply is null") {
		t.Errorf("list: %v, %v", grants, err)
	}
	page, err := c.Admin.Infrastructure.Zones.List(context.Background(), nil)
	if err == nil || page != nil {
		t.Errorf("object: %v, %v", page, err)
	}
}

func TestRequiredNilListIsRefusedBeforeSending(t *testing.T) {
	sent := false
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { sent = true; reply(w, 200, "[]") })
	_, err := c.Admin.Identity.Groups.Permissions.Replace(context.Background(), uuid.New(), GroupPermissionsRequest{})
	if err == nil || sent || !strings.Contains(err.Error(), "body.permission_ids is required and cannot be null") {
		t.Errorf("sent %v, err %v", sent, err)
	}
	if _, err := c.Admin.Identity.Groups.Permissions.Replace(context.Background(), uuid.New(), GroupPermissionsRequest{PermissionIds: []int{}}); err != nil || !sent {
		t.Errorf("empty list: sent %v, err %v", sent, err)
	}
}

func TestAllStartsOverOnEachTraversal(t *testing.T) {
	var pages []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		reply(w, 200, `{"data":[`+zone("a")+`],"page":`+page+`,"page_size":1,"total":2}`)
	})
	seq := c.Admin.Infrastructure.Zones.All(context.Background(), nil)
	for range 2 {
		for _, err := range seq {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if fmt.Sprint(pages) != "[0 1 0 1]" {
		t.Errorf("pages = %v", pages)
	}
}

func TestDeclaredProblemBodyAndHeaders(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"title":"Bad Request","status":400,"detail":"version mismatch","code":"IMPORT_VERSION_MISMATCH","details":{"expected":"1.20","actual":"1.18"}}`)
	})
	err := c.Admin.Platform.ConfigImports.Create(context.Background(), CreateConfigImportRequest{})
	var de *Error
	if !errors.As(err, &de) || !errors.Is(err, ErrBadRequest) {
		t.Fatalf("err = %v", err)
	}
	p, ok := de.Problem.(*ImportProblemDetail)
	if code, cerr := p.Code.Get(); !ok || cerr != nil || code != ImportErrorCodeIMPORTVERSIONMISMATCH {
		t.Errorf("problem = %#v", de.Problem)
	}
	if de.Header.Get("Retry-After") != "30" {
		t.Errorf("header = %v", de.Header)
	}
}

// truncated answers with status and a Content-Length its body never reaches.
func truncated(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Type: application/problem+json\r\nContent-Length: 200\r\n\r\n{\"title\":\"Forb", status, http.StatusText(status))
		_ = buf.Flush()
	}
}

func TestTruncatedErrorBodiesKeepTheirStatus(t *testing.T) {
	for _, traced := range []bool{false, true} {
		srv := httptest.NewServer(truncated(http.StatusForbidden))
		opts := []Option{WithHTTPClient(srv.Client())}
		if traced {
			opts = append(opts, WithTrace(io.Discard))
		}
		c, err := New(srv.URL, APIKeyAuth{Key: "k", Secret: "s"}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_, typedErr := c.Admin.Infrastructure.Zones.List(ctx, nil)
		_, doErr := c.Do(ctx, Request{Operation: "x", Method: "GET", Path: "/api/x"})
		_, loginErr := Login(ctx, srv.URL, "u", "p", opts...)
		for name, err := range map[string]error{"typed": typedErr, "Do": doErr, "Login": loginErr} {
			var de *Error
			if !errors.As(err, &de) || !errors.Is(err, ErrForbidden) || !strings.Contains(de.Detail, "could not be read in full") {
				t.Errorf("traced=%v %s: err = %v", traced, name, err)
			}
		}
		srv.Close()
	}
}

func ptr[T any](v T) *T { return &v }
