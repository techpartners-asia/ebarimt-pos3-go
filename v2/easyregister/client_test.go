package easyregister_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/easyregister"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/oidc"
)

func newClient(t *testing.T, h http.HandlerFunc, mod ...func(*easyregister.Config)) *easyregister.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := easyregister.Config{BaseURL: srv.URL, HTTPClient: srv.Client(), Timeout: 5 * time.Second}
	for _, m := range mod {
		m(&cfg)
	}
	return easyregister.New(cfg)
}

func reply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func asError(t *testing.T, err error) *ebarimt.Error {
	t.Helper()
	var e *ebarimt.Error
	require.True(t, errors.As(err, &e), "want *ebarimt.Error, got %T: %v", err, err)
	return e
}

func jsonBody(t *testing.T, r *http.Request) map[string]string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	var m map[string]string
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

// The docs' own example answers.
const (
	consumerDoc  = `{"regNo":"ТЕ8****818","loginName":"11223344","givenName":"Очир","familyName":"Даваа"}`
	foreignerDoc = `{"regNo":"******","loginName":"14154565","givenName":"O*********EG","familyName":"G*******KH","refund":"false","country":"KAZ","passportNo":"N****8907","fNumber":"******"}`
)

func TestConsumer(t *testing.T) {
	ctx := context.Background()
	t.Run("found, cyrillic register number is path-escaped", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/api/easy-register/api/info/consumer/АА01234567", r.URL.Path)
			assert.Contains(t, r.URL.RawPath+r.RequestURI, "%D0%90%D0%90", "register number must be percent-encoded")
			_, _ = w.Write([]byte(consumerDoc))
		})
		got, err := c.Consumer(ctx, "АА01234567")
		require.NoError(t, err)
		assert.Equal(t, easyregister.Consumer{RegNo: "ТЕ8****818", LoginName: "11223344", GivenName: "Очир", FamilyName: "Даваа"}, got)
	})
	t.Run("empty answer is ErrNotFound", func(t *testing.T) {
		c := newClient(t, reply(200, `{}`))
		_, err := c.Consumer(ctx, "АА01234567")
		assert.ErrorIs(t, err, ebarimt.ErrNotFound)
	})
	t.Run("http 404 is ErrNotFound", func(t *testing.T) {
		c := newClient(t, reply(404, `{"status":404,"message":"Not Found"}`))
		_, err := c.Consumer(ctx, "АА01234567")
		assert.ErrorIs(t, err, ebarimt.ErrNotFound)
		assert.Equal(t, 404, asError(t, err).HTTPStatus)
	})
	t.Run("http 401 is Rejected, not NotFound", func(t *testing.T) {
		c := newClient(t, reply(401, `{"status":401,"message":"Unauthorized"}`))
		_, err := c.Consumer(ctx, "x")
		e := asError(t, err)
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.NotErrorIs(t, err, ebarimt.ErrNotFound)
	})
	t.Run("empty identity is refused locally", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		_, err := c.Consumer(ctx, "")
		assert.Equal(t, ebarimt.Invalid, asError(t, err).Kind)
	})
	t.Run("transport error does not carry the register number", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close() // connection refused
		c := easyregister.New(easyregister.Config{BaseURL: srv.URL, Timeout: time.Second})
		_, err := c.Consumer(ctx, "АА01234567")
		e := asError(t, err)
		assert.Equal(t, ebarimt.Transport, e.Kind)
		assert.NotContains(t, err.Error(), "01234567")
		assert.NotContains(t, err.Error(), "%D0%90")
		_, _, err = c.RegisterForeigner(ctx, "EK2658447", "a@b.c")
		assert.NotContains(t, err.Error(), "EK2658447")
	})
	t.Run("error never carries the body", func(t *testing.T) {
		c := newClient(t, reply(200, `{"regNo":"ТЕ81234818","loginName":`)) // truncated
		_, err := c.Consumer(ctx, "x")
		assert.NotContains(t, err.Error(), "ТЕ81234818")
	})
}

func TestConsumerByPhoneOrNumber(t *testing.T) {
	ctx := context.Background()
	t.Run("by phone sends only phoneNum", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/easy-register/rest/v1/getProfile", r.URL.Path)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, map[string]string{"phoneNum": "99999999"}, jsonBody(t, r))
			_, _ = w.Write([]byte(`{"msg":"Амжилттай.","code":"success","status":200,"loginName":"11***475","email":"munguu****@yahoo.com"}`))
		})
		got, err := c.ConsumerByPhoneOrNumber(ctx, easyregister.ProfileQuery{PhoneNumber: "99999999"})
		require.NoError(t, err)
		assert.Equal(t, easyregister.Profile{LoginName: "11***475", Email: "munguu****@yahoo.com"}, got)
	})
	t.Run("by customer number sends only customerNo", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, map[string]string{"customerNo": "10038071"}, jsonBody(t, r))
			_, _ = w.Write([]byte(`{"msg":"ok","status":200,"loginName":"10***071"}`))
		})
		_, err := c.ConsumerByPhoneOrNumber(ctx, easyregister.ProfileQuery{CustomerNo: "10038071"})
		require.NoError(t, err)
	})
	t.Run("envelope status other than 200 is Rejected with its own words", func(t *testing.T) {
		c := newClient(t, reply(200, `{"msg":"Хэрэглэгч олдсонгүй","code":"error","status":500}`))
		_, err := c.ConsumerByPhoneOrNumber(ctx, easyregister.ProfileQuery{PhoneNumber: "1"})
		e := asError(t, err)
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "500", e.Status)
		assert.Equal(t, "Хэрэглэгч олдсонгүй", e.Message)
	})
	t.Run("neither field is refused locally", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		_, err := c.ConsumerByPhoneOrNumber(ctx, easyregister.ProfileQuery{})
		assert.Equal(t, ebarimt.Invalid, asError(t, err).Kind)
	})
}

func TestConfirmReceipt(t *testing.T) {
	ctx := context.Background()
	t.Run("sends customerNo and qrData", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/easy-register/rest/v1/approveQr", r.URL.Path)
			assert.Equal(t, map[string]string{"customerNo": "10038071", "qrData": "QR123"}, jsonBody(t, r))
			_, _ = w.Write([]byte(`{"msg":"Амжилттай.","code":"SUCCESS","status":200}`))
		})
		require.NoError(t, c.ConfirmReceipt(ctx, "10038071", "QR123"))
	})
	t.Run("refusal is Rejected", func(t *testing.T) {
		c := newClient(t, reply(200, `{"msg":"Баримт олдсонгүй","code":"ERROR","status":400}`))
		e := asError(t, c.ConfirmReceipt(ctx, "10038071", "QR"))
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "Баримт олдсонгүй", e.Message)
	})
	t.Run("every broken rule at once", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		e := asError(t, c.ConfirmReceipt(ctx, "12AB", ""))
		assert.Equal(t, ebarimt.Invalid, e.Kind)
		assert.Len(t, e.Violations, 2)
	})
	t.Run("answer lost after the request was written is Indeterminate", func(t *testing.T) {
		c := newClient(t, hangUp(t))
		e := asError(t, c.ConfirmReceipt(ctx, "10038071", "QR"))
		assert.Equal(t, ebarimt.Indeterminate, e.Kind)
	})
	t.Run("a 5xx is never retried", func(t *testing.T) {
		var calls atomic.Int32
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(503)
		}, func(cfg *easyregister.Config) { cfg.Retries = 3; cfg.RetryBackoff = time.Millisecond })
		require.Error(t, c.ConfirmReceipt(ctx, "10038071", "QR"))
		assert.EqualValues(t, 1, calls.Load())
	})
}

func TestConfirmReturn(t *testing.T) {
	ctx := context.Background()
	withKey := func(cfg *easyregister.Config) { cfg.APIKey = "key-1" }
	t.Run("sends the api key and both identifiers", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/easy-register/rest/v1/setReturnReceipt", r.URL.Path)
			assert.Equal(t, "key-1", r.Header.Get("X-API-KEY"))
			assert.Equal(t, map[string]string{"posRno": "000006123", "lotteryNumber": ""}, jsonBody(t, r))
			_, _ = w.Write([]byte(`{"msg":"Амжилттай","status":200,"code":null,"data":null}`))
		}, withKey)
		require.NoError(t, c.ConfirmReturn(ctx, easyregister.ReturnQuery{PosRNO: "000006123"}))
	})
	t.Run("without api key or identifier is refused locally", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		e := asError(t, c.ConfirmReturn(ctx, easyregister.ReturnQuery{}))
		assert.Equal(t, ebarimt.Invalid, e.Kind)
		assert.Len(t, e.Violations, 2)
	})
	t.Run("refusal is Rejected", func(t *testing.T) {
		c := newClient(t, reply(200, `{"msg":"Буцаагдаагүй баримт","status":400,"code":null,"data":null}`), withKey)
		e := asError(t, c.ConfirmReturn(ctx, easyregister.ReturnQuery{LotteryNumber: "AA11111111"}))
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "400", e.Status)
	})
}

func TestForeigner(t *testing.T) {
	ctx := context.Background()
	want := easyregister.Foreigner{RegNo: "******", LoginName: "14154565", GivenName: "O*********EG", FamilyName: "G*******KH", Country: "KAZ", PassportNo: "N****8907", FNumber: "******"}
	t.Run("by passport", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/api/easy-register/api/info/foreigner/M709R8406", r.URL.Path)
			_, _ = w.Write([]byte(foreignerDoc))
		})
		got, err := c.Foreigner(ctx, "M709R8406")
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})
	t.Run("by login name", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/api/easy-register/api/info/foreigner/customerNo/10038071", r.URL.Path)
			_, _ = w.Write([]byte(strings.Replace(foreignerDoc, `"refund":"false"`, `"refund":true`, 1)))
		})
		got, err := c.ForeignerByLoginName(ctx, "10038071")
		require.NoError(t, err)
		assert.True(t, got.Refund, "refund as a JSON boolean is read too")
	})
	t.Run("refund string true", func(t *testing.T) {
		c := newClient(t, reply(200, strings.Replace(foreignerDoc, `"refund":"false"`, `"refund":"true"`, 1)))
		got, err := c.Foreigner(ctx, "M709R8406")
		require.NoError(t, err)
		assert.True(t, got.Refund)
	})
	t.Run("bad login name is refused locally", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		_, err := c.ForeignerByLoginName(ctx, "1234567")
		assert.Equal(t, ebarimt.Invalid, asError(t, err).Kind)
	})
	t.Run("empty answer is ErrNotFound", func(t *testing.T) {
		c := newClient(t, reply(200, `{"regNo":null}`))
		_, err := c.Foreigner(ctx, "M709R8406")
		assert.ErrorIs(t, err, ebarimt.ErrNotFound)
	})
	t.Run("lookups retry a 5xx when asked", func(t *testing.T) {
		var calls atomic.Int32
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) < 3 {
				w.WriteHeader(502)
				return
			}
			_, _ = w.Write([]byte(foreignerDoc))
		}, func(cfg *easyregister.Config) { cfg.Retries = 2; cfg.RetryBackoff = time.Millisecond })
		_, err := c.Foreigner(ctx, "M709R8406")
		require.NoError(t, err)
		assert.EqualValues(t, 3, calls.Load())
	})
}

func TestRegisterForeigner(t *testing.T) {
	ctx := context.Background()
	t.Run("posts the email to the passport path", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/easy-register/api/info/foreigner/EK2658447", r.URL.Path)
			assert.Equal(t, map[string]string{"email": "visitor@example.com"}, jsonBody(t, r))
			_, _ = w.Write([]byte(`{"regNo":"******","loginName":"14154565","givenName":"O*********EG","familyName":"G*******KH","refund":"false","country":"KAZ","passportNo":"N****8907","message":"You are already registered. Please check your oc********@itc.gov.mn","fNumber":""}`))
		})
		got, msg, err := c.RegisterForeigner(ctx, "EK2658447", "visitor@example.com")
		require.NoError(t, err)
		assert.Equal(t, "14154565", got.LoginName)
		assert.Equal(t, "You are already registered. Please check your oc********@itc.gov.mn", msg)
	})
	t.Run("no account in the answer is Rejected with its message", func(t *testing.T) {
		c := newClient(t, reply(200, `{"message":"Invalid email"}`))
		_, _, err := c.RegisterForeigner(ctx, "EK2658447", "x")
		e := asError(t, err)
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "Invalid email", e.Message)
	})
	t.Run("missing fields are refused locally", func(t *testing.T) {
		c := newClient(t, func(http.ResponseWriter, *http.Request) { t.Fatal("must not send") })
		_, _, err := c.RegisterForeigner(ctx, "", "")
		assert.Len(t, asError(t, err).Violations, 2)
	})
}

func TestHost(t *testing.T) {
	t.Run("staging without BaseURL is refused, nothing guessed", func(t *testing.T) {
		c := easyregister.New(easyregister.Config{Environment: ebarimt.Staging})
		_, err := c.Consumer(context.Background(), "x")
		e := asError(t, err)
		assert.Equal(t, ebarimt.Invalid, e.Kind)
		assert.Equal(t, "Config.BaseURL", e.Violations[0].Field)
	})
	t.Run("redirects are not followed", func(t *testing.T) {
		c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
		})
		_, err := c.Consumer(context.Background(), "x")
		assert.Equal(t, 302, asError(t, err).HTTPStatus)
	})
}

// The bearer token from package oidc reaches the service.
func TestBearerFromOIDC(t *testing.T) {
	ctx := context.Background()
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"tok-1","expires_in":300,"token_type":"Bearer"}`))
	}))
	t.Cleanup(tokenSrv.Close)
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tok-1", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(consumerDoc))
	}))
	t.Cleanup(svc.Close)
	tok := oidc.Config{TokenURL: tokenSrv.URL, ClientID: oidc.ClientVATPS, Username: "easy-register-test", Password: "pw"}
	c := easyregister.New(easyregister.Config{BaseURL: svc.URL, HTTPClient: tok.HTTPClient(ctx, "")})
	_, err := c.Consumer(ctx, "АА01234567")
	require.NoError(t, err)
}

// hangUp reads the whole request, then drops the connection without answering.
func hangUp(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		hj, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hj.Hijack()
		require.NoError(t, err)
		_ = conn.(*net.TCPConn).SetLinger(0)
		_ = conn.Close()
	}
}
