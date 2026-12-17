// Package easyregister is the eBarimt easy-registration service (хялбар
// бүртгэл, host service.itc.gov.mn): it finds a buyer's eBarimt account and
// files a receipt straight into it, so the buyer need not scan the QR code
// (docs: https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787241185716-overview).
//
// Every call needs a bearer token. Build the Config.HTTPClient with package
// oidc, client_id oidc.ClientVATPS and the easy-registration service account
// (staging: easy-register-test):
//
//	tok := oidc.Config{TokenURL: ebarimt.Production.TokenURL(), ClientID: oidc.ClientVATPS, Username: u, Password: p}
//	er := easyregister.New(easyregister.Config{HTTPClient: tok.HTTPClient(ctx, "")})
//
// ConfirmReturn also needs the supplier's X-API-KEY (Config.APIKey).
//
// A Client has no mutable state after construction and is safe for concurrent
// use. The package logs nothing. Redirects are never followed. Lookups (GET)
// may retry when Config.Retries is set; the calls that change something never
// retry.
//
// Every failure is an *ebarimt.Error and never carries a response body: the
// answers hold citizens' names and register numbers. A lookup that was answered
// with no such person is Kind NotFound (errors.Is(err, ebarimt.ErrNotFound)).
// A change whose request was fully written and whose answer was then lost is
// Kind Indeterminate: look the subject up before trying again.
package easyregister

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/internal/httpx"
)

// pathPrefix is where the service lives on its host.
const pathPrefix = "/api/easy-register"

// Config configures a Client.
type Config struct {
	// Environment selects the documented host. The zero value is Production.
	// The docs publish no staging host for service.itc.gov.mn, so Staging
	// needs BaseURL.
	Environment ebarimt.Environment
	// BaseURL overrides the environment's host, e.g. "https://service.itc.gov.mn".
	// The "/api/easy-register" prefix is added by the client.
	BaseURL string
	// APIKey is the supplier's X-API-KEY, needed only by ConfirmReturn
	// (request it from posapi@itc.gov.mn).
	APIKey string
	// Timeout bounds each attempt. Zero means 90 seconds.
	Timeout time.Duration
	// Retries is how many extra attempts a lookup gets after a transport
	// failure or a 5xx answer. Zero (the default) means none. Calls that
	// change something are never retried.
	Retries int
	// RetryBackoff is the wait before the first retry, doubling after each.
	// Zero means 200ms.
	RetryBackoff time.Duration
	// HTTPClient carries the bearer token: use oidc.Config.HTTPClient. It is
	// copied; redirects are never followed regardless.
	HTTPClient *http.Client
}

// Client calls the easy-registration service.
type Client struct {
	base    string
	apiKey  string
	retries int
	backoff time.Duration
	doer    *httpx.Doer
}

// New builds a Client from cfg. A missing host (Staging without BaseURL) is
// reported by the first call as an Invalid error.
func New(cfg Config) *Client {
	base := cfg.BaseURL
	if base == "" {
		base = cfg.Environment.ServiceURL()
	}
	backoff := cfg.RetryBackoff
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	retries := cfg.Retries
	if retries < 0 {
		retries = 0
	}
	return &Client{
		base:    strings.TrimRight(base, "/"),
		apiKey:  cfg.APIKey,
		retries: retries,
		backoff: backoff,
		doer:    httpx.New(cfg.HTTPClient, cfg.Timeout),
	}
}

// Consumer is a Mongolian citizen's eBarimt account.
type Consumer struct {
	RegNo      string // register number (masked by the service, e.g. "ТЕ8****818")
	LoginName  string // the 8-digit eBarimt customer number; send it as a receipt's consumerNo
	GivenName  string
	FamilyName string
}

// Consumer finds a citizen by register number or civil ID (civilId):
// GET /api/easy-register/api/info/consumer/{identity}
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787241300465).
// An answer without a customer number, or HTTP 404, is ErrNotFound.
func (c *Client) Consumer(ctx context.Context, identity string) (Consumer, error) {
	const op = "easyregister.Consumer"
	if identity == "" {
		return Consumer{}, invalid(op, "identity", "required")
	}
	var d struct {
		RegNo      string `json:"regNo"`
		LoginName  string `json:"loginName"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	}
	if err := c.lookup(ctx, op, "/api/info/consumer/"+url.PathEscape(identity), &d); err != nil {
		return Consumer{}, err
	}
	if d.LoginName == "" {
		return Consumer{}, notFound(op, "consumer not found")
	}
	return Consumer{RegNo: d.RegNo, LoginName: d.LoginName, GivenName: d.GivenName, FamilyName: d.FamilyName}, nil
}

// Profile is what the service tells about an account found by phone number or
// customer number. Both values come back masked ("11***475").
type Profile struct {
	LoginName string
	Email     string
}

// ProfileQuery names an account by phone number or by customer number; give at
// least one.
type ProfileQuery struct {
	PhoneNumber string // phoneNum
	CustomerNo  string // customerNo: the 8- or 9-digit eBarimt login name
}

// ConsumerByPhoneOrNumber finds an account by phone number or customer number:
// POST /api/easy-register/rest/v1/getProfile
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787241529220).
// An envelope status other than 200 is Rejected with the service's own msg.
func (c *Client) ConsumerByPhoneOrNumber(ctx context.Context, q ProfileQuery) (Profile, error) {
	const op = "easyregister.ConsumerByPhoneOrNumber"
	if q.PhoneNumber == "" && q.CustomerNo == "" {
		return Profile{}, invalid(op, "PhoneNumber / CustomerNo", "one of them is required")
	}
	body := map[string]string{}
	if q.PhoneNumber != "" {
		body["phoneNum"] = q.PhoneNumber
	}
	if q.CustomerNo != "" {
		body["customerNo"] = q.CustomerNo
	}
	// getProfile only reads, so it may retry like a lookup.
	res, err := c.withRetry(ctx, func() (httpx.Result, error) {
		return c.post(ctx, op, "/rest/v1/getProfile", nil, body)
	})
	if err != nil {
		return Profile{}, err
	}
	var d struct {
		envelope
		LoginName string `json:"loginName"`
		Email     string `json:"email"`
	}
	if err := decodeEnvelope(op, res, &d, &d.envelope); err != nil {
		return Profile{}, err
	}
	return Profile{LoginName: d.LoginName, Email: d.Email}, nil
}

// ConfirmReceipt files an issued receipt into a citizen's eBarimt account,
// already confirmed: POST /api/easy-register/rest/v1/approveQr
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787241649037).
// customerNo is the 8- or 9-digit login name, qrData the receipt's qrData.
// Never retried; a lost answer after the request was written is Indeterminate.
func (c *Client) ConfirmReceipt(ctx context.Context, customerNo, qrData string) error {
	const op = "easyregister.ConfirmReceipt"
	var v []ebarimt.Violation
	if !isCustomerNo(customerNo) {
		v = append(v, ebarimt.Violation{Field: "customerNo", Rule: "8 or 9 digits"})
	}
	if qrData == "" {
		v = append(v, ebarimt.Violation{Field: "qrData", Rule: "required"})
	}
	if len(v) > 0 {
		return &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: v}
	}
	res, err := c.post(ctx, op, "/rest/v1/approveQr", nil, map[string]string{"customerNo": customerNo, "qrData": qrData})
	if err != nil {
		return indeterminate(err, res)
	}
	var env envelope
	return decodeEnvelope(op, res, &env, &env)
}

// ReturnQuery names a returned receipt by its ДДТД (PosRNO, the receipt id) or
// by its lottery number; give at least one.
type ReturnQuery struct {
	PosRNO        string // posRno
	LotteryNumber string // lotteryNumber
}

// ConfirmReturn confirms the return of an easy-registered receipt:
// POST /api/easy-register/rest/v1/setReturnReceipt
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787242433082).
// It applies only to lottery receipts issued through PosAPI, after the receipt
// was returned (posapi.ReturnReceipt). Returning a batch's head receipt
// deactivates its sub-receipts; a sub-receipt cannot be returned alone. Needs
// Config.APIKey. Never retried; a lost answer after the request was written is
// Indeterminate.
func (c *Client) ConfirmReturn(ctx context.Context, q ReturnQuery) error {
	const op = "easyregister.ConfirmReturn"
	var v []ebarimt.Violation
	if q.PosRNO == "" && q.LotteryNumber == "" {
		v = append(v, ebarimt.Violation{Field: "PosRNO / LotteryNumber", Rule: "one of them is required"})
	}
	if c.apiKey == "" {
		v = append(v, ebarimt.Violation{Field: "Config.APIKey", Rule: "required"})
	}
	if len(v) > 0 {
		return &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: v}
	}
	body := map[string]string{"posRno": q.PosRNO, "lotteryNumber": q.LotteryNumber}
	res, err := c.post(ctx, op, "/rest/v1/setReturnReceipt", http.Header{"X-Api-Key": {c.apiKey}}, body)
	if err != nil {
		return indeterminate(err, res)
	}
	var env envelope
	return decodeEnvelope(op, res, &env, &env)
}

// Foreigner is a foreign visitor's eBarimt account.
type Foreigner struct {
	RegNo      string
	LoginName  string // eBarimt customer number; send it as a receipt's consumerNo
	GivenName  string
	FamilyName string
	// Refund reports whether the visitor claims a VAT refund. The service
	// sends it as the string "true"/"false".
	Refund     bool
	Country    string // e.g. "KAZ"
	PassportNo string
	FNumber    string // F register number issued by the border authority
}

type foreignerWire struct {
	RegNo      string          `json:"regNo"`
	LoginName  string          `json:"loginName"`
	GivenName  string          `json:"givenName"`
	FamilyName string          `json:"familyName"`
	Refund     json.RawMessage `json:"refund"`
	Country    string          `json:"country"`
	PassportNo string          `json:"passportNo"`
	FNumber    string          `json:"fNumber"`
	Message    string          `json:"message"`
}

func (w foreignerWire) foreigner() Foreigner {
	refund, _ := strconv.ParseBool(httpx.RawString(w.Refund))
	return Foreigner{
		RegNo: w.RegNo, LoginName: w.LoginName, GivenName: w.GivenName, FamilyName: w.FamilyName,
		Refund: refund, Country: w.Country, PassportNo: w.PassportNo, FNumber: w.FNumber,
	}
}

// Foreigner finds a foreign visitor by passport number or F register number:
// GET /api/easy-register/api/info/foreigner/{identity}
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787241950999).
// An answer without a customer number, or HTTP 404, is ErrNotFound.
func (c *Client) Foreigner(ctx context.Context, identity string) (Foreigner, error) {
	const op = "easyregister.Foreigner"
	if identity == "" {
		return Foreigner{}, invalid(op, "identity", "required")
	}
	return c.foreigner(ctx, op, "/api/info/foreigner/"+url.PathEscape(identity))
}

// ForeignerByLoginName finds a foreign visitor by eBarimt login name:
// GET /api/easy-register/api/info/foreigner/customerNo/{loginName}
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787242157697).
func (c *Client) ForeignerByLoginName(ctx context.Context, loginName string) (Foreigner, error) {
	const op = "easyregister.ForeignerByLoginName"
	if !isCustomerNo(loginName) {
		return Foreigner{}, invalid(op, "loginName", "8 or 9 digits")
	}
	return c.foreigner(ctx, op, "/api/info/foreigner/customerNo/"+url.PathEscape(loginName))
}

func (c *Client) foreigner(ctx context.Context, op, path string) (Foreigner, error) {
	var d foreignerWire
	if err := c.lookup(ctx, op, path, &d); err != nil {
		return Foreigner{}, err
	}
	if d.LoginName == "" {
		return Foreigner{}, notFound(op, "foreigner not found")
	}
	return d.foreigner(), nil
}

// RegisterForeigner registers a foreign visitor in eBarimt by passport number
// and email: POST /api/easy-register/api/info/foreigner/{passportNo}
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787242300524).
// It returns the account and the service's message, which also says when the
// visitor was registered already ("You are already registered. ..."). An
// answer without a customer number is Rejected with that message. Never
// retried; a lost answer after the request was written is Indeterminate.
func (c *Client) RegisterForeigner(ctx context.Context, passportNo, email string) (Foreigner, string, error) {
	const op = "easyregister.RegisterForeigner"
	var v []ebarimt.Violation
	if passportNo == "" {
		v = append(v, ebarimt.Violation{Field: "passportNo", Rule: "required"})
	}
	if email == "" {
		v = append(v, ebarimt.Violation{Field: "email", Rule: "required"})
	}
	if len(v) > 0 {
		return Foreigner{}, "", &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: v}
	}
	res, err := c.post(ctx, op, "/api/info/foreigner/"+url.PathEscape(passportNo), nil, map[string]string{"email": email})
	if err != nil {
		return Foreigner{}, "", indeterminate(err, res)
	}
	var d foreignerWire
	if err := json.Unmarshal(res.Body, &d); err != nil {
		return Foreigner{}, "", httpx.Undecodable(op, res.Status, err)
	}
	if d.LoginName == "" {
		return Foreigner{}, "", &ebarimt.Error{Kind: ebarimt.Rejected, Op: op, HTTPStatus: res.Status, Message: d.Message}
	}
	return d.foreigner(), d.Message, nil
}

// envelope is the {msg,code,status} wrapper of the /rest/v1 calls.
type envelope struct {
	Msg    string          `json:"msg"`
	Code   json.RawMessage `json:"code"`
	Status json.RawMessage `json:"status"`
}

// decodeEnvelope decodes a 2xx answer into dst, whose envelope is env. A
// status other than 200 is Rejected with the envelope's own status and msg.
func decodeEnvelope(op string, res httpx.Result, dst any, env *envelope) error {
	if err := json.Unmarshal(res.Body, dst); err != nil {
		return httpx.Undecodable(op, res.Status, err)
	}
	if st := httpx.RawString(env.Status); st != "200" {
		return &ebarimt.Error{Kind: ebarimt.Rejected, Op: op, HTTPStatus: res.Status, Status: st, Message: env.Msg}
	}
	return nil
}

func (c *Client) url(op, path string) (string, error) {
	if c.base == "" {
		return "", invalid(op, "Config.BaseURL", "required: no documented host for this environment")
	}
	return c.base + pathPrefix + path, nil
}

// lookup performs a GET (with retries) and decodes the plain-object answer
// into dst. HTTP 404 is NotFound.
func (c *Client) lookup(ctx context.Context, op, path string, dst any) error {
	target, err := c.url(op, path)
	if err != nil {
		return err
	}
	res, err := c.withRetry(ctx, func() (httpx.Result, error) {
		res, err := c.doer.Do(ctx, op, http.MethodGet, target, nil, nil)
		return res, c.redact(err)
	})
	if err != nil {
		var e *ebarimt.Error
		if errors.As(err, &e) && e.HTTPStatus == http.StatusNotFound {
			e.Kind = ebarimt.NotFound
		}
		return err
	}
	if err := json.Unmarshal(res.Body, dst); err != nil {
		return httpx.Undecodable(op, res.Status, err)
	}
	return nil
}

func (c *Client) post(ctx context.Context, op, path string, header http.Header, body any) (httpx.Result, error) {
	target, err := c.url(op, path)
	if err != nil {
		return httpx.Result{}, err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return httpx.Result{}, &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Err: err}
	}
	res, err := c.doer.Do(ctx, op, http.MethodPost, target, header, b)
	return res, c.redact(err)
}

// redact removes the request URL from a transport error's text: the path
// carries register, passport and customer numbers.
func (c *Client) redact(err error) error {
	var e *ebarimt.Error
	if !errors.As(err, &e) {
		return err
	}
	var ue *url.Error
	if errors.As(e.Err, &ue) {
		e.Err = &url.Error{Op: ue.Op, URL: c.base + pathPrefix + "/…", Err: ue.Err}
	}
	return err
}

func (c *Client) withRetry(ctx context.Context, call func() (httpx.Result, error)) (httpx.Result, error) {
	wait := c.backoff
	for attempt := 0; ; attempt++ {
		res, err := call()
		if err == nil || attempt >= c.retries || !retryable(err) {
			return res, err
		}
		select {
		case <-ctx.Done():
			return res, err
		case <-time.After(wait):
		}
		wait *= 2
	}
}

// retryable: a transport failure, or a 5xx answer.
func retryable(err error) bool {
	var e *ebarimt.Error
	if !errors.As(err, &e) {
		return false
	}
	if e.Kind == ebarimt.Transport && e.Err != nil && e.HTTPStatus == 0 {
		return true
	}
	return e.HTTPStatus >= 500
}

// indeterminate turns a transport failure after the request was fully
// written into Kind Indeterminate: the service may have acted on it.
func indeterminate(err error, res httpx.Result) error {
	var e *ebarimt.Error
	if errors.As(err, &e) && e.Kind == ebarimt.Transport && e.Err != nil && res.Written {
		e.Kind = ebarimt.Indeterminate
	}
	return err
}

func isCustomerNo(s string) bool {
	if len(s) != 8 && len(s) != 9 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func invalid(op, field, rule string) *ebarimt.Error {
	return &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: []ebarimt.Violation{{Field: field, Rule: rule}}}
}

func notFound(op, msg string) *ebarimt.Error {
	return &ebarimt.Error{Kind: ebarimt.NotFound, Op: op, HTTPStatus: http.StatusOK, Message: msg}
}
