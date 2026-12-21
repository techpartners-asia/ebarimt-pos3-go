package taxauthority

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/shopspring/decimal"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
	"github.com/techpartners-asia/ebarimt-pos3-go/v2/internal/httpx"
)

// ReceiptKind selects which receipts a sales breakdown covers (the request's
// "status" number).
type ReceiptKind int

const (
	AllReceipts     ReceiptKind = iota // every sales receipt
	B2BReceipts                        // receipts between businesses
	LotteryReceipts                    // end-consumer receipts, the ones with a lottery
	Invoices                           // invoices
	BatchHeaders                       // header receipts of a batch
)

// SalesQuery selects a slice of the merchant's sales. Year and Month are sent
// as given; the docs type them as strings and give no format.
type SalesQuery struct {
	Year  string // required
	Month string // required
	Day   string // optional: empty means the whole month
	Kind  ReceiptKind
	// First and Last are the 1-based positions of the first and last receipt
	// to return (startCount, endCount).
	First int
	Last  int
}

// Sale is one receipt of a sales breakdown. Amounts keep the service's own
// precision (six decimal places), so they are decimals, not money.Amount.
type Sale struct {
	PosSystemID     string // posSid
	ReceiptID       string // posRno, the 33-digit ДДТД
	Date            string // posRdate, "2006-01-02 15:04:05"
	Total           decimal.Decimal
	VAT             decimal.Decimal
	CityTax         decimal.Decimal
	Net             decimal.Decimal
	Source          string // fromType: "POS" or "ebarimt"
	BuyerRegisterNo string
	BuyerName       string
	PosNo           string
	OperatorName    string
	District        string // the district's name, not its code
	ParentInvoiceID string // prParentRno, when the receipt settles an invoice
}

// SalesPage is one slice of a sales breakdown.
type SalesPage struct {
	Items []Sale
	Total int // receipts matching the query, across all slices
}

// SalesBreakdown reads the caller's own sales receipts:
// POST /api/tpi/receipt/getSalesTotalData
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787237873935).
//
// Production answers only between 01:00 and 07:00; staging has no such limit.
func (c *Client) SalesBreakdown(ctx context.Context, q SalesQuery) (SalesPage, error) {
	const op = "taxauthority.SalesBreakdown"
	var v []ebarimt.Violation
	if q.Year == "" {
		v = append(v, ebarimt.Violation{Field: "query.year", Rule: "required"})
	}
	if q.Month == "" {
		v = append(v, ebarimt.Violation{Field: "query.month", Rule: "required"})
	}
	if q.Kind < AllReceipts || q.Kind > BatchHeaders {
		v = append(v, ebarimt.Violation{Field: "query.kind", Rule: "unknown receipt kind"})
	}
	if q.First < 0 || q.Last < q.First {
		v = append(v, ebarimt.Violation{Field: "query.first / query.last", Rule: "0 <= first <= last"})
	}
	if len(v) > 0 {
		return SalesPage{}, &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: v}
	}
	env, status, res, err := c.post(ctx, op, "/api/tpi/receipt/getSalesTotalData", struct {
		Year       string `json:"year"`
		Month      string `json:"month"`
		Day        string `json:"day,omitempty"`
		Status     int    `json:"status"`
		StartCount int    `json:"startCount"`
		EndCount   int    `json:"endCount"`
	}{q.Year, q.Month, q.Day, int(q.Kind), q.First, q.Last})
	if err != nil {
		return SalesPage{}, err
	}
	if status != 200 {
		return SalesPage{}, env.Rejected(op, res)
	}
	type row struct {
		PosSid       string          `json:"posSid"`
		PosRno       string          `json:"posRno"`
		PosRdate     string          `json:"posRdate"`
		PosRamt      decimal.Decimal `json:"posRamt"`
		CityTax      decimal.Decimal `json:"cityTax"` // the service spells it "citytax"; matching ignores case
		PosVamt      decimal.Decimal `json:"posVamt"`
		NetAmt       decimal.Decimal `json:"netAmt"`
		FromType     string          `json:"fromType"`
		CsmrRegNo    string          `json:"csmrRegNo"`
		CsmrName     string          `json:"csmrName"`
		PosNo        string          `json:"posNo"`
		OperatorName string          `json:"operatorName"`
		DistrictCode string          `json:"districtCode"`
		PrParentRno  string          `json:"prParentRno"`
	}
	// The docs' field table names the rows "list"; their example and the live
	// service use "content". Both are read.
	var d struct {
		Content   []row `json:"content"`
		List      []row `json:"list"`
		PageModel struct {
			TotalElements int `json:"totalElements"`
		} `json:"pageModel"`
	}
	if !httpx.IsNull(env.Data) {
		if err := json.Unmarshal(env.Data, &d); err != nil {
			return SalesPage{}, httpx.Undecodable(op, http.StatusOK, err)
		}
	}
	rows := d.Content
	if rows == nil {
		rows = d.List
	}
	page := SalesPage{Total: d.PageModel.TotalElements, Items: make([]Sale, len(rows))}
	for i, r := range rows {
		page.Items[i] = Sale{
			PosSystemID: r.PosSid, ReceiptID: r.PosRno, Date: r.PosRdate,
			Total: r.PosRamt, VAT: r.PosVamt, CityTax: r.CityTax, Net: r.NetAmt,
			Source: r.FromType, BuyerRegisterNo: r.CsmrRegNo, BuyerName: r.CsmrName,
			PosNo: r.PosNo, OperatorName: r.OperatorName, District: r.DistrictCode, ParentInvoiceID: r.PrParentRno,
		}
	}
	return page, nil
}

// PurchasesQuery selects the purchases of a parent company's subsidiaries.
// Dates are sent as given; the service answers with "2006-01-02 15:04:05".
type PurchasesQuery struct {
	ParentRegisterNo string
	// SubsidiaryRegisterNos limits the answer to these subsidiaries. Empty
	// means the parent company's own purchases.
	SubsidiaryRegisterNos []string
	StartDate             string
	EndDate               string
}

// Purchase is one receipt a company bought on.
type Purchase struct {
	ReceiptID        string // prPosRno
	SellerName       string
	SellerRegisterNo string
	BuyerRegisterNo  string
	Date             string // "2006-01-02 15:04:05"
	Total            decimal.Decimal
	VAT              decimal.Decimal
	CityTax          decimal.Decimal
	Net              decimal.Decimal
	Source           string // fromType: "INVOICE" or "POS API"
	ReceiptType      string // "ТӨЛБӨРИЙН БАРИМТ" or "НЭХЭМЖЛЭХ"
}

// PurchaseReport is the purchases of one company over the queried period.
type PurchaseReport struct {
	RegisterNo string
	StartDate  string
	EndDate    string
	Purchases  []Purchase
}

// SubsidiaryPurchases reads the purchases of a parent company's subsidiaries:
// POST /api/tpi/receipt/getSaleListERP
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787239628242).
func (c *Client) SubsidiaryPurchases(ctx context.Context, q PurchasesQuery) ([]PurchaseReport, error) {
	const op = "taxauthority.SubsidiaryPurchases"
	env, status, res, err := c.post(ctx, op, "/api/tpi/receipt/getSaleListERP", struct {
		Pin       string   `json:"pin,omitempty"`
		StartDate string   `json:"startDate,omitempty"`
		SubPin    []string `json:"subPin,omitempty"`
		EndDate   string   `json:"endDate,omitempty"`
	}{q.ParentRegisterNo, q.StartDate, q.SubsidiaryRegisterNos, q.EndDate})
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, env.Rejected(op, res)
	}
	type report struct {
		StartDate string `json:"startDate"`
		EndDate   string `json:"endDate"`
		RegNo     string `json:"regNo"`
		List      []struct {
			PrPosRno      string          `json:"prPosRno"`
			Name          string          `json:"name"`
			RegNo         string          `json:"regNo"`
			BuyerRegNo    string          `json:"buyerRegNo"`
			Date          string          `json:"date"`
			AmountVat     decimal.Decimal `json:"amountVat"`
			AmountCityTax decimal.Decimal `json:"amountCityTax"`
			AmountTotal   decimal.Decimal `json:"amountTotal"`
			AmountNet     decimal.Decimal `json:"amountNet"`
			FromType      string          `json:"fromType"`
			ReceiptType   string          `json:"receiptType"`
		} `json:"receiptBuyModelList"`
	}
	var reports []report
	switch {
	case httpx.IsNull(env.Data):
	case strings.HasPrefix(strings.TrimSpace(string(env.Data)), "["):
		err = json.Unmarshal(env.Data, &reports)
	default: // a single report, as older versions of the service answered
		var one report
		if err = json.Unmarshal(env.Data, &one); err == nil {
			reports = []report{one}
		}
	}
	if err != nil {
		return nil, httpx.Undecodable(op, http.StatusOK, err)
	}
	out := make([]PurchaseReport, len(reports))
	for i, r := range reports {
		pr := PurchaseReport{RegisterNo: r.RegNo, StartDate: r.StartDate, EndDate: r.EndDate, Purchases: make([]Purchase, len(r.List))}
		for j, p := range r.List {
			pr.Purchases[j] = Purchase{
				ReceiptID: p.PrPosRno, SellerName: p.Name, SellerRegisterNo: p.RegNo, BuyerRegisterNo: p.BuyerRegNo,
				Date: p.Date, Total: p.AmountTotal, VAT: p.AmountVat, CityTax: p.AmountCityTax, Net: p.AmountNet,
				Source: p.FromType, ReceiptType: p.ReceiptType,
			}
		}
		out[i] = pr
	}
	return out, nil
}
