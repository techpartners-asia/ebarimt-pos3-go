// Package taxauthority calls the authenticated receipt services of the tax
// authority (host api.ebarimt.mn, staging st-api.ebarimt.mn): a merchant's own
// sales breakdown, a parent company's subsidiary purchases, and an operator's
// requests to register merchants and tenants.
//
// Every call needs a bearer token (Config.TokenSource, see package oidc with
// oidc.ClientVATPS) and the supplier's X-API-KEY (Config.APIKey).
//
// A Client has no mutable state after construction and is safe for concurrent
// use. The package logs nothing and retries nothing. Redirects are never
// followed. Every failure is an *ebarimt.Error.
package taxauthority

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/internal/httpx"
)

// Config configures a Client.
type Config struct {
	// Environment selects the documented host. The zero value is Production.
	Environment ebarimt.Environment
	// BaseURL overrides the environment's host.
	BaseURL string
	// TokenSource supplies the bearer token, e.g.
	// oidc.Config{...ClientID: oidc.ClientVATPS}.TokenSource(ctx). Required.
	TokenSource oauth2.TokenSource
	// APIKey is the supplier's X-API-KEY (request it from posapi@itc.gov.mn).
	APIKey string
	// Timeout bounds each request end to end. Zero means 90 seconds.
	Timeout time.Duration
	// HTTPClient is used instead of the default transport. It is copied;
	// redirects are never followed regardless.
	HTTPClient *http.Client
}

// Client calls the tax authority's receipt services.
type Client struct {
	base   string
	tokens oauth2.TokenSource
	apiKey string
	doer   *httpx.Doer
}

// New builds a Client from cfg. A missing TokenSource is reported by the first
// call, as an Invalid error.
func New(cfg Config) *Client {
	base := cfg.BaseURL
	if base == "" {
		base = cfg.Environment.RegistryURL()
	}
	return &Client{
		base:   strings.TrimRight(base, "/"),
		tokens: cfg.TokenSource,
		apiKey: cfg.APIKey,
		doer:   httpx.New(cfg.HTTPClient, cfg.Timeout),
	}
}

// post sends body as JSON and returns the answer's envelope and numeric status.
func (c *Client) post(ctx context.Context, op, path string, body any) (httpx.Envelope, int, httpx.Result, error) {
	var env httpx.Envelope
	header, err := httpx.AuthHeader(op, c.tokens, c.apiKey)
	if err != nil {
		return env, 0, httpx.Result{}, err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return env, 0, httpx.Result{}, &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Err: err}
	}
	res, err := c.doer.Do(ctx, op, http.MethodPost, c.base+path, header, data)
	if err != nil {
		return env, 0, res, err
	}
	env, status, err := httpx.ParseEnvelope(op, res)
	return env, status, res, err
}
