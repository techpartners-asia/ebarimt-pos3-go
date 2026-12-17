package structs

import (
	"github.com/techpartners-asia/ebarimt-pos3-go/constants"
)

type (
	CreateInputModel struct {
		MailTo       string                 `json:"mail_to"`
		TotalAmount  float64                `json:"total_amount"`
		TotalVat     float64                `json:"total_vat"`
		TotalCityTax float64                `json:"total_city_tax"`
		CustomerTin  string                 `json:"customer_tin"` // хэрэглэгчийн TIN дугаар
		OrgCode      string                 `json:"org_code"`     // хэрэглэгчийн регистрийн дугаар
		BranchNo     string                 `json:"branch_no"`
		DistrictCode string                 `json:"district_code"`
		Payments     []Payment              `json:"payments"` // Хоосон явуулбал , Payments нь автоматаар Card төлбөр болгон
		Items        []CreateItemInputModel `json:"items"`
		ReportMonth  *string                `json:"report_month"`
		ConsumerNo   string                 `json:"consumer_no"` // хэрэглэгчийн ebarimt дугаар
		// DB           *gorm.DB               // Хоосон байж болно. Хэрвээ байвал, database дээр хадгална автоматаар
	}

	CreateItemInputModel struct {
		Name               string            `json:"name"`
		TaxType            constants.TaxType `json:"tax_type"`
		ClassificationCode string            `json:"classification_code"`
		Qty                float64           `json:"qty"`
		IsCityTax          bool              `json:"is_city_tax"`
		IsIncludedTax      bool              `json:"is_included_tax"`
		MeasureUnit        string            `json:"measure_unit"`
		TotalAmount        float64           `json:"total_amount"`
		TaxProductCode     string            `json:"tax_product_code"`
	}

	CalculateTotalsOutputModel struct {
		TotalVat     float64 `json:"total_vat"`
		TotalCityTax float64 `json:"total_city_tax"`
		TotalAmount  float64 `json:"total_amount"`
	}
)
