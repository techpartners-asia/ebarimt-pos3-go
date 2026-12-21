package httpx

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/oauth2"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
)

// Envelope is the {msg,status,code,data} wrapper of the tax-authority services.
type Envelope struct {
	Msg    string          `json:"msg"`
	Status json.RawMessage `json:"status"`
	Code   string          `json:"code"`
	Data   json.RawMessage `json:"data"`
}

// ParseEnvelope decodes the envelope of a 2xx answer and returns its numeric
// status. A status that is not a number is a Rejected error carrying the
// envelope's own words. The caller decides what each numeric status means.
func ParseEnvelope(op string, res Result) (env Envelope, status int, err error) {
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return env, 0, Undecodable(op, res.Status, err)
	}
	n, convErr := strconv.Atoi(RawString(env.Status))
	if convErr != nil {
		return env, 0, env.Rejected(op, res)
	}
	return env, n, nil
}

// Rejected is the error for an envelope whose status says no.
func (e Envelope) Rejected(op string, res Result) *ebarimt.Error {
	return &ebarimt.Error{Kind: ebarimt.Rejected, Op: op, HTTPStatus: res.Status, Status: RawString(e.Status), Message: e.Msg}
}

// IsNull reports whether raw is absent or JSON null.
func IsNull(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s == "" || s == "null"
}

// Invalid is the error for a call refused locally because of one field.
func Invalid(op, field, rule string) *ebarimt.Error {
	return &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: []ebarimt.Violation{{Field: field, Rule: rule}}}
}

// AuthHeader builds the headers of an authenticated call: a bearer token from
// ts and, when apiKey is not empty, X-API-KEY. A nil ts is an Invalid error;
// a failed token request is returned as the token source reported it.
func AuthHeader(op string, ts oauth2.TokenSource, apiKey string) (http.Header, error) {
	if ts == nil {
		return nil, Invalid(op, "Config.TokenSource", "required: see package oidc")
	}
	tok, err := ts.Token()
	if err != nil {
		if _, ok := err.(*ebarimt.Error); ok {
			return nil, err
		}
		return nil, &ebarimt.Error{Kind: ebarimt.Transport, Op: op, Err: err}
	}
	h := http.Header{"Authorization": []string{"Bearer " + tok.AccessToken}}
	if apiKey != "" {
		h["X-Api-Key"] = []string{apiKey}
	}
	return h, nil
}
