package taxauthority

import (
	"context"
	"encoding/json"

	ebarimt "github.com/techpartners-asia/ebarimt-pos3-go/v2"
)

// Registration is the outcome of a registration request that was accepted in
// whole or in part.
type Registration struct {
	Message string // the service's own summary
	// Unsent lists the TINs the request could not be sent for, each as the
	// service words it: "<tin> - <reason>". Empty when every TIN went through.
	Unsent []string
}

// RegisterMerchants asks, as an operator, to register merchants at one of the
// operator's POS: POST /api/tpi/receipt/saveOprMerchants
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787212937758).
func (c *Client) RegisterMerchants(ctx context.Context, posNo string, merchantTINs []string) (Registration, error) {
	const op = "taxauthority.RegisterMerchants"
	var v []ebarimt.Violation
	if posNo == "" {
		v = append(v, ebarimt.Violation{Field: "posNo", Rule: "required"})
	}
	if len(merchantTINs) == 0 {
		v = append(v, ebarimt.Violation{Field: "merchantTINs", Rule: "at least one TIN"})
	}
	if len(v) > 0 {
		return Registration{}, &ebarimt.Error{Kind: ebarimt.Invalid, Op: op, Violations: v}
	}
	return c.register(ctx, op, "/api/tpi/receipt/saveOprMerchants", struct {
		PosNo        string   `json:"posNo"`
		MerchantTins []string `json:"merchantTins"`
	}{posNo, merchantTINs})
}

// RegisterTenants asks, as a lessor, to register tenants:
// POST /api/tpi/receipt/saveOprLessors
// (https://developer.itc.gov.mn/detail/proj-1787042993564?item=api-1787213078978).
func (c *Client) RegisterTenants(ctx context.Context, tenantTINs []string) (Registration, error) {
	const op = "taxauthority.RegisterTenants"
	if len(tenantTINs) == 0 {
		return Registration{}, &ebarimt.Error{Kind: ebarimt.Invalid, Op: op,
			Violations: []ebarimt.Violation{{Field: "tenantTINs", Rule: "at least one TIN"}}}
	}
	return c.register(ctx, op, "/api/tpi/receipt/saveOprLessors", struct {
		MerchantTins []string `json:"merchantTins"`
	}{tenantTINs})
}

// register reads the answer both services share: status 200 when every TIN
// was sent, 201 when some were not, with the reasons listed in data.
func (c *Client) register(ctx context.Context, op, path string, body any) (Registration, error) {
	env, status, res, err := c.post(ctx, op, path, body)
	if err != nil {
		return Registration{}, err
	}
	if status != 200 && status != 201 {
		return Registration{}, env.Rejected(op, res)
	}
	reg := Registration{Message: env.Msg}
	// data is a list of reasons on a partial answer and a plain string or null
	// otherwise; only the list carries information.
	_ = json.Unmarshal(env.Data, &reg.Unsent)
	return reg, nil
}
