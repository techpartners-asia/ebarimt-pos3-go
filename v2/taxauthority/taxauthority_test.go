package taxauthority_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/taxauthority"
)

type call struct {
	path   string
	header http.Header
	body   map[string]any
}

// newClient serves one canned answer and records what was asked.
func newClient(t *testing.T, status int, answer string, mod ...func(*taxauthority.Config)) (*taxauthority.Client, *call) {
	t.Helper()
	got := &call{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		got.path, got.header = r.URL.Path, r.Header
		b, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(b, &got.body))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(srv.Close)
	cfg := taxauthority.Config{
		BaseURL: srv.URL, HTTPClient: srv.Client(), Timeout: 5 * time.Second, APIKey: "key-1",
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok-1"}),
	}
	for _, m := range mod {
		m(&cfg)
	}
	return taxauthority.New(cfg), got
}

func asError(t *testing.T, err error) *ebarimt.Error {
	t.Helper()
	var e *ebarimt.Error
	require.True(t, errors.As(err, &e), "want *ebarimt.Error, got %T: %v", err, err)
	return e
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

var ctx = context.Background()

func TestSalesBreakdown(t *testing.T) {
	// The docs' own example answer.
	const answer = `{"msg":"Амжилттай","status":200,"code":null,"data":{"content":[{"posSid":"32***73","posRno":"0000054355*******0907000001014141","posRdate":"2023-09-07 22:50:46","posRamt":3000,"citytax":0,"posVamt":272.727273,"netAmt":2727.272727,"fromType":"ebarimt","csmrRegNo":"20***25","csmrName":"МОНГ","posNo":"001","operatorName":"TEST OPERATOR 1","districtCode":"Архангай"}],"pageModel":{"totalElements":10}}}`

	t.Run("sends the query with both credentials and reads the page", func(t *testing.T) {
		c, got := newClient(t, 200, answer)
		page, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{Year: "2023", Month: "09", Kind: taxauthority.LotteryReceipts, First: 1, Last: 100})
		require.NoError(t, err)

		assert.Equal(t, "/api/tpi/receipt/getSalesTotalData", got.path)
		assert.Equal(t, "Bearer tok-1", got.header.Get("Authorization"))
		assert.Equal(t, "key-1", got.header.Get("X-API-KEY"))
		assert.Equal(t, map[string]any{"year": "2023", "month": "09", "status": 2.0, "startCount": 1.0, "endCount": 100.0}, got.body,
			"an empty day is left out")

		assert.Equal(t, 10, page.Total)
		require.Len(t, page.Items, 1)
		s := page.Items[0]
		assert.Equal(t, "0000054355*******0907000001014141", s.ReceiptID)
		assert.Equal(t, "2023-09-07 22:50:46", s.Date)
		assert.True(t, dec("3000").Equal(s.Total))
		assert.True(t, dec("272.727273").Equal(s.VAT), "six decimal places survive")
		assert.True(t, dec("2727.272727").Equal(s.Net))
		assert.True(t, s.CityTax.IsZero())
		assert.Equal(t, "Архангай", s.District)
	})
	t.Run("reads rows under the docs' other name, list", func(t *testing.T) {
		c, _ := newClient(t, 200, `{"status":200,"data":{"list":[{"posRno":"1","citytax":54.9}],"pageModel":{"totalElements":1}}}`)
		page, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{Year: "2023", Month: "09", Day: "07"})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.True(t, dec("54.9").Equal(page.Items[0].CityTax))
	})
	t.Run("an envelope status other than 200 is Rejected with its own words", func(t *testing.T) {
		c, _ := newClient(t, 200, `{"msg":"Зөвхөн 01:00-07:00","status":403,"data":null}`)
		_, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{Year: "2023", Month: "09"})
		e := asError(t, err)
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "403", e.Status)
		assert.Equal(t, "Зөвхөн 01:00-07:00", e.Message)
	})
	t.Run("a bad query is refused before anything is sent", func(t *testing.T) {
		c, got := newClient(t, 200, answer)
		_, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{First: 5, Last: 1, Kind: 9})
		e := asError(t, err)
		assert.Equal(t, ebarimt.Invalid, e.Kind)
		assert.Len(t, e.Violations, 4)
		assert.Empty(t, got.path, "nothing was sent")
	})
	t.Run("no token source is Invalid", func(t *testing.T) {
		c, got := newClient(t, 200, answer, func(cfg *taxauthority.Config) { cfg.TokenSource = nil })
		_, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{Year: "2023", Month: "09"})
		assert.Equal(t, ebarimt.Invalid, asError(t, err).Kind)
		assert.Empty(t, got.path)
	})
	t.Run("http 401 is an error even with a success-looking body", func(t *testing.T) {
		c, _ := newClient(t, 401, answer)
		_, err := c.SalesBreakdown(ctx, taxauthority.SalesQuery{Year: "2023", Month: "09"})
		assert.Equal(t, 401, asError(t, err).HTTPStatus)
	})
}

func TestSubsidiaryPurchases(t *testing.T) {
	// The docs' own example answer.
	const answer = `{"msg":"Амжилттай","status":200,"code":null,"data":[{"startDate":"2024-01-01 00:00:00","endDate":"2024-04-30 23:59:59","regNo":"99119911","receiptBuyModelList":[{"prPosRno":"000005743087000240101000001411087","name":"ГУР","regNo":"57***85","buyerRegNo":"57***87","date":"2024-01-01 03:34:36","amountVat":252.272727,"amountCitytax":0,"amountTotal":2775,"amountNet":2522.727273,"fromType":"INVOICE","receiptType":"ТӨЛБӨРИЙН БАРИМТ"}]}]}`

	c, got := newClient(t, 200, answer)
	reports, err := c.SubsidiaryPurchases(ctx, taxauthority.PurchasesQuery{
		ParentRegisterNo: "99119911", SubsidiaryRegisterNos: []string{"5743087"}, StartDate: "2024-01-01", EndDate: "2024-04-30",
	})
	require.NoError(t, err)
	assert.Equal(t, "/api/tpi/receipt/getSaleListERP", got.path)
	assert.Equal(t, map[string]any{"pin": "99119911", "subPin": []any{"5743087"}, "startDate": "2024-01-01", "endDate": "2024-04-30"}, got.body)

	require.Len(t, reports, 1)
	assert.Equal(t, "99119911", reports[0].RegisterNo)
	require.Len(t, reports[0].Purchases, 1)
	p := reports[0].Purchases[0]
	assert.Equal(t, "000005743087000240101000001411087", p.ReceiptID)
	assert.Equal(t, "57***85", p.SellerRegisterNo)
	assert.True(t, dec("2775").Equal(p.Total))
	assert.True(t, dec("252.272727").Equal(p.VAT))
	assert.Equal(t, "INVOICE", p.Source)
	assert.Equal(t, "ТӨЛБӨРИЙН БАРИМТ", p.ReceiptType)

	t.Run("a single report object is read too", func(t *testing.T) {
		c, _ := newClient(t, 200, `{"status":200,"data":{"regNo":"1","receiptBuyModelList":[]}}`)
		reports, err := c.SubsidiaryPurchases(ctx, taxauthority.PurchasesQuery{})
		require.NoError(t, err)
		require.Len(t, reports, 1)
		assert.Equal(t, "1", reports[0].RegisterNo)
	})
}

func TestRegisterMerchants(t *testing.T) {
	t.Run("all sent", func(t *testing.T) {
		c, got := newClient(t, 200, `{"msg":"Амжилттай","status":200,"code":null,"data":null}`)
		reg, err := c.RegisterMerchants(ctx, "10000001", []string{"33101500642"})
		require.NoError(t, err)
		assert.Equal(t, "/api/tpi/receipt/saveOprMerchants", got.path)
		assert.Equal(t, map[string]any{"posNo": "10000001", "merchantTins": []any{"33101500642"}}, got.body)
		assert.Equal(t, taxauthority.Registration{Message: "Амжилттай"}, reg)
	})
	t.Run("status 201 lists what was not sent, as in the docs' example", func(t *testing.T) {
		c, _ := newClient(t, 201, `{"msg":"Дутуу илгээгдлээ.","status":201,"code":null,"data":["33101500642 - хүлээгдэж байна","80001057582 - нэмэх боломжгүй."]}`)
		reg, err := c.RegisterMerchants(ctx, "10000001", []string{"33101500642", "80001057582"})
		require.NoError(t, err)
		assert.Equal(t, "Дутуу илгээгдлээ.", reg.Message)
		assert.Equal(t, []string{"33101500642 - хүлээгдэж байна", "80001057582 - нэмэх боломжгүй."}, reg.Unsent)
	})
	t.Run("any other status is Rejected", func(t *testing.T) {
		c, _ := newClient(t, 200, `{"msg":"Эрхгүй","status":400,"data":null}`)
		_, err := c.RegisterMerchants(ctx, "10000001", []string{"1"})
		e := asError(t, err)
		assert.Equal(t, ebarimt.Rejected, e.Kind)
		assert.Equal(t, "Эрхгүй", e.Message)
	})
	t.Run("pos number and TINs are required", func(t *testing.T) {
		c, got := newClient(t, 200, `{}`)
		_, err := c.RegisterMerchants(ctx, "", nil)
		assert.Len(t, asError(t, err).Violations, 2)
		assert.Empty(t, got.path)
	})
}

func TestRegisterTenants(t *testing.T) {
	c, got := newClient(t, 200, `{"msg":"Түрээслэгч нэмэх хүсэлт амжилттай илгээгдлээ.","status":200,"code":null,"data":"string"}`)
	reg, err := c.RegisterTenants(ctx, []string{"61200064714"})
	require.NoError(t, err)
	assert.Equal(t, "/api/tpi/receipt/saveOprLessors", got.path)
	assert.Equal(t, map[string]any{"merchantTins": []any{"61200064714"}}, got.body)
	assert.Equal(t, "Түрээслэгч нэмэх хүсэлт амжилттай илгээгдлээ.", reg.Message)
	assert.Empty(t, reg.Unsent, "a plain string in data carries nothing")
}

func TestDefaultHostFollowsTheEnvironment(t *testing.T) {
	var host string
	rt := roundTripper(func(r *http.Request) (*http.Response, error) {
		host = r.URL.Host
		return nil, errors.New("stop")
	})
	c := taxauthority.New(taxauthority.Config{
		Environment: ebarimt.Staging, HTTPClient: &http.Client{Transport: rt},
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"}),
	})
	_, err := c.RegisterTenants(ctx, []string{"1"})
	assert.Equal(t, ebarimt.Transport, asError(t, err).Kind)
	assert.Equal(t, "st-api.ebarimt.mn", host)
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
