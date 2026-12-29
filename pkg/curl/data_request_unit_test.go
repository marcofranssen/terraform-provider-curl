package curl

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/marcofranssen/terraform-provider-curl/pkg/transport"
)

var basicAuthTFType = tftypes.Object{
	AttributeTypes: map[string]tftypes.Type{
		"username": tftypes.String,
		"password": tftypes.String,
	},
}

func getTestDataSource(t *testing.T, token string) (*curlRequestDataSource, schema.Schema) {
	t.Helper()

	ctx := context.Background()
	ds := NewCurlRequestDataSource().(*curlRequestDataSource)

	var schemaResp datasource.SchemaResponse
	ds.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("unexpected schema diagnostics: %v", schemaResp.Diagnostics)
	}

	client, err := NewClient(ctx, HttpClientOptions{token: token})
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}

	var configResp datasource.ConfigureResponse
	ds.Configure(ctx, datasource.ConfigureRequest{ProviderData: client}, &configResp)
	if configResp.Diagnostics.HasError() {
		t.Fatalf("unexpected configure diagnostics: %v", configResp.Diagnostics)
	}

	return ds, schemaResp.Schema
}

func makeRequestConfig(t *testing.T, dsSchema schema.Schema, uri, method string, headers map[string]string, basicAuthVal tftypes.Value) tfsdk.Config {
	t.Helper()

	ctx := context.Background()

	headersType := tftypes.Map{ElementType: tftypes.String}
	var headersVal tftypes.Value
	if headers == nil {
		headersVal = tftypes.NewValue(headersType, nil)
	} else {
		headerElems := make(map[string]tftypes.Value, len(headers))
		for k, v := range headers {
			headerElems[k] = tftypes.NewValue(tftypes.String, v)
		}
		headersVal = tftypes.NewValue(headersType, headerElems)
	}

	raw := tftypes.NewValue(dsSchema.Type().TerraformType(ctx), map[string]tftypes.Value{
		"id":                   tftypes.NewValue(tftypes.Number, nil),
		"uri":                  tftypes.NewValue(tftypes.String, uri),
		"http_method":          tftypes.NewValue(tftypes.String, method),
		"data":                 tftypes.NewValue(tftypes.String, nil),
		"headers":              headersVal,
		"basic_auth":           basicAuthVal,
		"response_status_code": tftypes.NewValue(tftypes.Number, nil),
		"response_body":        tftypes.NewValue(tftypes.String, nil),
	})

	return tfsdk.Config{
		Schema: dsSchema,
		Raw:    raw,
	}
}

func makeEmptyState(dsSchema schema.Schema, cfg tfsdk.Config) tfsdk.State {
	return tfsdk.State{
		Schema: dsSchema,
		Raw:    cfg.Raw.Copy(),
	}
}

func basicAuthObjectValue(username, password any) tftypes.Value {
	return tftypes.NewValue(basicAuthTFType, map[string]tftypes.Value{
		"username": tftypes.NewValue(tftypes.String, username),
		"password": tftypes.NewValue(tftypes.String, password),
	})
}

func TestCurlRequestDataSource_SchemaBasicAuth(t *testing.T) {
	_, dsSchema := getTestDataSource(t, "")

	attr, ok := dsSchema.Attributes["basic_auth"]
	if !ok {
		t.Fatal("expected basic_auth attribute in curl_request schema")
	}

	nested, ok := attr.(schema.SingleNestedAttribute)
	if !ok {
		t.Fatalf("expected basic_auth to be schema.SingleNestedAttribute, got %T", attr)
	}
	if !nested.Optional || nested.Required {
		t.Fatalf("expected basic_auth to be optional, got Optional=%v Required=%v", nested.Optional, nested.Required)
	}

	userAttr, ok := nested.Attributes["username"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("expected basic_auth.username to be schema.StringAttribute, got %T", nested.Attributes["username"])
	}
	if !userAttr.Required {
		t.Fatal("expected basic_auth.username to be Required")
	}
	if userAttr.Sensitive {
		t.Fatal("expected basic_auth.username not to be Sensitive")
	}

	passAttr, ok := nested.Attributes["password"].(schema.StringAttribute)
	if !ok {
		t.Fatalf("expected basic_auth.password to be schema.StringAttribute, got %T", nested.Attributes["password"])
	}
	if !passAttr.Required {
		t.Fatal("expected basic_auth.password to be Required")
	}
	if !passAttr.Sensitive {
		t.Fatal("expected basic_auth.password to be Sensitive")
	}

	server, err := providerserver.NewProtocol6WithError(New())()
	if err != nil {
		t.Fatalf("failed to create protocol v6 provider server: %v", err)
	}
	protoSchemaResp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema failed: %v", err)
	}
	if len(protoSchemaResp.Diagnostics) > 0 {
		t.Fatalf("unexpected GetProviderSchema diagnostics: %v", protoSchemaResp.Diagnostics)
	}
	if _, ok := protoSchemaResp.DataSourceSchemas["curl_request"]; !ok {
		t.Fatal("expected curl_request in protocol v6 data source schemas")
	}
}

func TestCurlRequestDataSource_BasicAuthHeaderSent(t *testing.T) {
	const (
		expectedUser = "alice"
		expectedPass = "s3cr3t:p@ss word!"
	)
	expectedHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte(expectedUser+":"+expectedPass))

	var (
		gotAuthHeader string
		gotUser       string
		gotPass       string
		gotBasicOK    bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		gotUser, gotPass, gotBasicOK = r.BasicAuth()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	ds, dsSchema := getTestDataSource(t, "")
	cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, nil, basicAuthObjectValue(expectedUser, expectedPass))

	ctx := context.Background()
	var validateResp datasource.ValidateConfigResponse
	ds.ValidateConfig(ctx, datasource.ValidateConfigRequest{Config: cfg}, &validateResp)
	if validateResp.Diagnostics.HasError() {
		t.Fatalf("unexpected ValidateConfig diagnostics: %v", validateResp.Diagnostics)
	}

	readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
	ds.Read(ctx, datasource.ReadRequest{Config: cfg}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("unexpected Read diagnostics: %v", readResp.Diagnostics)
	}

	if gotAuthHeader != expectedHeader {
		t.Fatalf("Authorization header mismatch: got %q, want %q", gotAuthHeader, expectedHeader)
	}
	if !gotBasicOK || gotUser != expectedUser || gotPass != expectedPass {
		t.Fatalf("BasicAuth mismatch: got (%q, %q, %v), want (%q, %q, true)", gotUser, gotPass, gotBasicOK, expectedUser, expectedPass)
	}

	var state requestDataSourceModel
	if diags := readResp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("failed reading state: %v", diags)
	}
	if state.ResponseStatusCode.ValueInt64() != http.StatusOK {
		t.Fatalf("unexpected status code in state: got %d, want %d", state.ResponseStatusCode.ValueInt64(), http.StatusOK)
	}
	if state.ResponseBody.ValueString() != `{"ok":true}` {
		t.Fatalf("unexpected body in state: got %q", state.ResponseBody.ValueString())
	}
}

func TestCurlRequestDataSource_NoBasicAuth_NoAuthorizationHeader(t *testing.T) {
	var (
		hasAuthHeader bool
		gotAuthHeader string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, hasAuthHeader = r.Header["Authorization"]
		gotAuthHeader = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	ds, dsSchema := getTestDataSource(t, "")
	cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, nil, tftypes.NewValue(basicAuthTFType, nil))

	ctx := context.Background()
	readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
	ds.Read(ctx, datasource.ReadRequest{Config: cfg}, &readResp)
	if readResp.Diagnostics.HasError() {
		t.Fatalf("unexpected Read diagnostics: %v", readResp.Diagnostics)
	}

	if hasAuthHeader {
		t.Fatalf("expected no Authorization header when neither basic_auth nor token nor manual header is set, got %q", gotAuthHeader)
	}
}

func TestCurlRequestDataSource_AuthorizationPrecedence(t *testing.T) {
	const (
		user           = "bob"
		pass           = "top-secret"
		providerToken  = "provider-oauth-token"
		manualHeader   = "Bearer manual-header-token"
		expectedBasic  = "Basic Ym9iOnRvcC1zZWNyZXQ="
		expectedBearer = "Bearer provider-oauth-token"
	)

	tests := []struct {
		name           string
		providerToken  string
		headers        map[string]string
		basicAuth      tftypes.Value
		wantAuthHeader string
	}{
		{
			name:           "manual Authorization header without basic_auth",
			providerToken:  "",
			headers:        map[string]string{"Authorization": manualHeader},
			basicAuth:      tftypes.NewValue(basicAuthTFType, nil),
			wantAuthHeader: manualHeader,
		},
		{
			name:           "basic_auth overrides manual Authorization header",
			providerToken:  "",
			headers:        map[string]string{"Authorization": manualHeader},
			basicAuth:      basicAuthObjectValue(user, pass),
			wantAuthHeader: expectedBasic,
		},
		{
			name:           "basic_auth overrides lowercase manual authorization header",
			providerToken:  "",
			headers:        map[string]string{"authorization": manualHeader},
			basicAuth:      basicAuthObjectValue(user, pass),
			wantAuthHeader: expectedBasic,
		},
		{
			name:           "provider token applies when no basic_auth or manual header",
			providerToken:  providerToken,
			headers:        nil,
			basicAuth:      tftypes.NewValue(basicAuthTFType, nil),
			wantAuthHeader: expectedBearer,
		},
		{
			name:           "basic_auth overrides provider token",
			providerToken:  providerToken,
			headers:        nil,
			basicAuth:      basicAuthObjectValue(user, pass),
			wantAuthHeader: expectedBasic,
		},
		{
			name:           "manual Authorization header overrides provider token",
			providerToken:  providerToken,
			headers:        map[string]string{"Authorization": manualHeader},
			basicAuth:      tftypes.NewValue(basicAuthTFType, nil),
			wantAuthHeader: manualHeader,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotHeaders []string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotHeaders = r.Header.Values("Authorization")
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			ds, dsSchema := getTestDataSource(t, tc.providerToken)
			cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, tc.headers, tc.basicAuth)

			ctx := context.Background()
			readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
			ds.Read(ctx, datasource.ReadRequest{Config: cfg}, &readResp)
			if readResp.Diagnostics.HasError() {
				t.Fatalf("unexpected Read diagnostics: %v", readResp.Diagnostics)
			}

			if len(gotHeaders) != 1 || gotHeaders[0] != tc.wantAuthHeader {
				t.Fatalf("Authorization header values mismatch: got %v, want [%q]", gotHeaders, tc.wantAuthHeader)
			}
		})
	}
}

func TestCurlRequestDataSource_PartialBasicAuthErrorsAndSendsNoRequest(t *testing.T) {
	const secretPassword = "do-not-leak-this-password"

	tests := []struct {
		name      string
		basicAuth tftypes.Value
	}{
		{
			name:      "only username set (password null)",
			basicAuth: basicAuthObjectValue("alice", nil),
		},
		{
			name:      "only password set (username null)",
			basicAuth: basicAuthObjectValue(nil, secretPassword),
		},
		{
			name:      "empty password",
			basicAuth: basicAuthObjectValue("alice", ""),
		},
		{
			name:      "empty username",
			basicAuth: basicAuthObjectValue("", secretPassword),
		},
		{
			name:      "both empty",
			basicAuth: basicAuthObjectValue("", ""),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var requestCount atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestCount.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			ds, dsSchema := getTestDataSource(t, "")
			cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, nil, tc.basicAuth)
			ctx := context.Background()

			var validateResp datasource.ValidateConfigResponse
			ds.ValidateConfig(ctx, datasource.ValidateConfigRequest{Config: cfg}, &validateResp)
			if !validateResp.Diagnostics.HasError() {
				t.Fatal("expected ValidateConfig error diagnostic for partial basic_auth, got none")
			}
			for _, d := range validateResp.Diagnostics {
				if strings.Contains(d.Summary(), secretPassword) || strings.Contains(d.Detail(), secretPassword) {
					t.Fatalf("ValidateConfig diagnostic leaked password: %s / %s", d.Summary(), d.Detail())
				}
			}

			readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
			ds.Read(ctx, datasource.ReadRequest{Config: cfg}, &readResp)
			if !readResp.Diagnostics.HasError() {
				t.Fatal("expected Read error diagnostic for partial basic_auth, got none")
			}
			if requestCount.Load() != 0 {
				t.Fatalf("expected 0 HTTP requests on invalid basic_auth, got %d", requestCount.Load())
			}
			for _, d := range readResp.Diagnostics {
				if strings.Contains(d.Summary(), secretPassword) || strings.Contains(d.Detail(), secretPassword) {
					t.Fatalf("Read diagnostic leaked password: %s / %s", d.Summary(), d.Detail())
				}
			}
		})
	}
}

func TestCurlRequestDataSource_ValidateConfigAllowsUnknownValues(t *testing.T) {
	tests := []struct {
		name      string
		basicAuth tftypes.Value
	}{
		{
			name:      "unknown basic_auth object",
			basicAuth: tftypes.NewValue(basicAuthTFType, tftypes.UnknownValue),
		},
		{
			name:      "known username with unknown password",
			basicAuth: basicAuthObjectValue("alice", tftypes.UnknownValue),
		},
		{
			name:      "unknown username with known password",
			basicAuth: basicAuthObjectValue(tftypes.UnknownValue, "secret"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ds, dsSchema := getTestDataSource(t, "")
			cfg := makeRequestConfig(t, dsSchema, "https://example.com", http.MethodGet, nil, tc.basicAuth)

			var validateResp datasource.ValidateConfigResponse
			ds.ValidateConfig(context.Background(), datasource.ValidateConfigRequest{Config: cfg}, &validateResp)
			if validateResp.Diagnostics.HasError() {
				t.Fatalf("expected no ValidateConfig errors for unknown values, got: %v", validateResp.Diagnostics)
			}
		})
	}
}

func TestCurlRequestDataSource_ReadRejectsUnknownBasicAuth(t *testing.T) {
	tests := []struct {
		name      string
		basicAuth tftypes.Value
	}{
		{
			name:      "unknown basic_auth object",
			basicAuth: tftypes.NewValue(basicAuthTFType, tftypes.UnknownValue),
		},
		{
			name:      "known username with unknown password",
			basicAuth: basicAuthObjectValue("alice", tftypes.UnknownValue),
		},
		{
			name:      "unknown username with known password",
			basicAuth: basicAuthObjectValue(tftypes.UnknownValue, "secret"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var requestCount atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requestCount.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			ds, dsSchema := getTestDataSource(t, "")
			cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, nil, tc.basicAuth)

			readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
			ds.Read(context.Background(), datasource.ReadRequest{Config: cfg}, &readResp)
			if !readResp.Diagnostics.HasError() {
				t.Fatal("expected Read error diagnostic for unknown basic_auth value, got none")
			}
			if requestCount.Load() != 0 {
				t.Fatalf("expected 0 HTTP requests on unknown basic_auth, got %d", requestCount.Load())
			}
		})
	}
}

func TestCurlRequestDataSource_BasicAuthDoesNotLeakCredentialsToLogsOrErrors(t *testing.T) {
	const (
		user     = "audit-user"
		password = "super-sensitive-password-98765"
	)
	encoded := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("unauthorized"))
	}))
	defer srv.Close()

	var logBuf bytes.Buffer
	ds, dsSchema := getTestDataSource(t, "")
	ds.client = &http.Client{
		Transport: transport.TeeRoundTripper{
			RoundTripper: http.DefaultTransport,
			Writer:       &logBuf,
		},
	}

	cfg := makeRequestConfig(t, dsSchema, srv.URL, http.MethodGet, nil, basicAuthObjectValue(user, password))
	readResp := datasource.ReadResponse{State: makeEmptyState(dsSchema, cfg)}
	ds.Read(context.Background(), datasource.ReadRequest{Config: cfg}, &readResp)

	if !readResp.Diagnostics.HasError() {
		t.Fatal("expected error diagnostic on HTTP 401 response")
	}

	logged := logBuf.String()
	for _, secret := range []string{password, encoded, "Authorization"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("TeeRoundTripper log output leaked %q: %q", secret, logged)
		}
		for _, d := range readResp.Diagnostics {
			if strings.Contains(d.Summary(), secret) || strings.Contains(d.Detail(), secret) {
				t.Fatalf("Read error diagnostic leaked %q: %s / %s", secret, d.Summary(), d.Detail())
			}
		}
	}
}
