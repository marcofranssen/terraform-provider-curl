package curl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
)

// Ensure the implementation satisfies the expected interfaces.
var (
	_ datasource.DataSource                   = &curlRequestDataSource{}
	_ datasource.DataSourceWithConfigure      = &curlRequestDataSource{}
	_ datasource.DataSourceWithValidateConfig = &curlRequestDataSource{}
)

// NewCurlRequestDataSource instantiates a new curl request data source.
func NewCurlRequestDataSource() datasource.DataSource {
	return &curlRequestDataSource{}
}

type curlRequestDataSource struct {
	client *http.Client
}

// Configure implements datasource.DataSourceWithConfigure.
func (d *curlRequestDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*HttpClient)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected http.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)

		return
	}
	d.client = client.httpClient
}

// Metadata returns the resoure type name.
func (*curlRequestDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_request"
}

type basicAuthModel struct {
	Username types.String `tfsdk:"username"`
	Password types.String `tfsdk:"password"`
}

type requestDataSourceModel struct {
	ID                 types.Int64  `tfsdk:"id"`
	URI                types.String `tfsdk:"uri"`
	HTTPMethod         types.String `tfsdk:"http_method"`
	Data               types.String `tfsdk:"data"`
	Headers            types.Map    `tfsdk:"headers"`
	BasicAuth          types.Object `tfsdk:"basic_auth"`
	ResponseStatusCode types.Int64  `tfsdk:"response_status_code"`
	ResponseBody       types.String `tfsdk:"response_body"`
}

// Schema implements datasource.DataSource.
func (*curlRequestDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Provision a Dex oauth2 client.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Computed: true,
			},
			"uri": schema.StringAttribute{
				Description: "URI of resource you'd like to retrieve via HTTP(s).",
				Required:    true,
			},
			"http_method": schema.StringAttribute{
				Description: "HTTP method like GET, POST, PUT, DELETE, PATCH.",
				Required:    true,
			},
			"data": schema.StringAttribute{
				Description: "The data sent in the request.",
				Optional:    true,
			},
			"headers": schema.MapAttribute{
				Description: "Headers sent in the request.",
				Optional:    true,
				ElementType: types.StringType,
			},
			"basic_auth": schema.SingleNestedAttribute{
				Description: "HTTP Basic authentication credentials sent in the request. Takes precedence over any Authorization header in headers and any provider-level token.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"username": schema.StringAttribute{
						Description: "Username for HTTP Basic authentication.",
						Required:    true,
					},
					"password": schema.StringAttribute{
						Description: "Password for HTTP Basic authentication.",
						Required:    true,
						Sensitive:   true,
					},
				},
			},
			"response_status_code": schema.Int64Attribute{
				Description: "HTTP Statuscode returned from the HTTP request.",
				Computed:    true,
			},
			"response_body": schema.StringAttribute{
				Description: "Response body returned from the HTTP request.",
				Computed:    true,
			},
		},
	}
}

func extractBasicAuth(ctx context.Context, basicAuthObj types.Object) (*basicAuthModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	if basicAuthObj.IsNull() || basicAuthObj.IsUnknown() {
		return nil, diags
	}

	var auth basicAuthModel
	diags.Append(basicAuthObj.As(ctx, &auth, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return nil, diags
	}

	if auth.Username.IsNull() || (!auth.Username.IsUnknown() && auth.Username.ValueString() == "") {
		diags.AddAttributeError(
			path.Root("basic_auth").AtName("username"),
			"Invalid basic_auth configuration",
			"Both username and password must be provided as non-empty values when basic_auth is configured.",
		)
	}

	if auth.Password.IsNull() || (!auth.Password.IsUnknown() && auth.Password.ValueString() == "") {
		diags.AddAttributeError(
			path.Root("basic_auth").AtName("password"),
			"Invalid basic_auth configuration",
			"Both username and password must be provided as non-empty values when basic_auth is configured.",
		)
	}

	if diags.HasError() {
		return nil, diags
	}

	return &auth, diags
}

// ValidateConfig implements datasource.DataSourceWithValidateConfig.
func (*curlRequestDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var config requestDataSourceModel

	diags := req.Config.Get(ctx, &config)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, diags = extractBasicAuth(ctx, config.BasicAuth)
	resp.Diagnostics.Append(diags...)
}

// Read implements datasource.DataSource.
func (d *curlRequestDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state requestDataSourceModel

	diags := req.Config.Get(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	basicAuth, diags := extractBasicAuth(ctx, state.BasicAuth)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.BasicAuth.IsUnknown() || (basicAuth != nil && (basicAuth.Username.IsUnknown() || basicAuth.Password.IsUnknown())) {
		resp.Diagnostics.AddAttributeError(
			path.Root("basic_auth"),
			"Invalid basic_auth configuration",
			"Both username and password must be known values when making the request.",
		)
		return
	}

	data := state.Data.ValueString()

	var body io.Reader
	if strings.Trim(data, " \t\r\n") != "" {
		body = strings.NewReader(data)
	} else {
		body = bytes.NewReader([]byte{})
	}

	httpRequest, err := http.NewRequest(state.HTTPMethod.ValueString(), state.URI.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to create http.Request",
			err.Error(),
		)
		return
	}

	headers := make(map[string]types.String, len(state.Headers.Elements()))
	diags = state.Headers.ElementsAs(ctx, &headers, false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	for header, value := range headers {
		httpRequest.Header.Set(header, value.ValueString())
	}

	if basicAuth != nil {
		httpRequest.SetBasicAuth(basicAuth.Username.ValueString(), basicAuth.Password.ValueString())
	}

	r, err := d.client.Do(httpRequest)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to make http.Request",
			err.Error(),
		)
		return
	}
	defer r.Body.Close()

	if r.StatusCode >= http.StatusBadRequest {
		resp.Diagnostics.AddError(
			"Request failed",
			fmt.Sprintf("http_status: %s", r.Status),
		)
		return
	}

	responseData, err := io.ReadAll(r.Body)
	if err != nil {
		resp.Diagnostics.AddError(
			"Failed reading response body",
			err.Error(),
		)
		return
	}

	state.ID = types.Int64Value(int64(time.Now().Unix()))
	state.ResponseStatusCode = types.Int64Value(int64(r.StatusCode))
	state.ResponseBody = types.StringValue(string(responseData))

	// Set state
	diags = resp.State.Set(ctx, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
}
