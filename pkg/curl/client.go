package curl

import (
	"context"
	"net/http"

	"golang.org/x/oauth2"

	"github.com/marcofranssen/terraform-provider-curl/pkg/log"
	"github.com/marcofranssen/terraform-provider-curl/pkg/transport"
)

type HttpClientOptions struct {
	token string
}

type HttpClient struct {
	httpClient *http.Client
}

// fallbackAuthRoundTripper delegates to authTransport only when the request
// does not already include an Authorization header (for example, from
// per-request basic_auth or headers).
type fallbackAuthRoundTripper struct {
	authTransport http.RoundTripper
	baseTransport http.RoundTripper
}

func (t fallbackAuthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Authorization") != "" {
		return t.baseTransport.RoundTrip(req)
	}

	return t.authTransport.RoundTrip(req)
}

func NewClient(ctx context.Context, opts HttpClientOptions) (*HttpClient, error) {
	var c *http.Client
	var baseTransport http.RoundTripper = http.DefaultTransport

	if opts.token != "" {
		ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: opts.token})
		c = oauth2.NewClient(ctx, ts)
		if oauthTransport, ok := c.Transport.(*oauth2.Transport); ok && oauthTransport.Base != nil {
			baseTransport = oauthTransport.Base
		}
		c.Transport = fallbackAuthRoundTripper{
			authTransport: c.Transport,
			baseTransport: baseTransport,
		}
	} else {
		c = &http.Client{
			Transport: baseTransport,
		}
	}

	c.Transport = transport.TeeRoundTripper{
		RoundTripper: c.Transport,
		Writer:       log.NewTFLogger(ctx),
	}

	return &HttpClient{httpClient: c}, nil
}
