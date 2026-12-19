package purchases

import (
	"math"
	"net/url"
	"strings"

	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
)

type canonicalOrderDigestInput struct {
	MerchantName        string     `json:"merchant_name"`
	MerchantDomain      string     `json:"merchant_domain"`
	MerchantMCC         string     `json:"merchant_mcc"`
	Currency            string     `json:"currency"`
	LineItems           []LineItem `json:"line_items"`
	SubtotalMinor       int64      `json:"subtotal_minor"`
	ShippingMinor       int64      `json:"shipping_minor"`
	TaxMinor            int64      `json:"tax_minor"`
	FeesMinor           int64      `json:"fees_minor"`
	TotalMinor          int64      `json:"total_minor"`
	ToleranceBps        int        `json:"tolerance_bps"`
	MaxChargeMinor      int64      `json:"max_charge_minor"`
	ShippingAddressHash string     `json:"shipping_address_hash"`
	ReturnPolicySummary string     `json:"return_policy_summary"`
	CheckoutMode        string     `json:"checkout_mode"`
	CheckoutURL         string     `json:"checkout_url"`
}

func ComputeOrderDigest(order *Order) (string, error) {
	if order == nil {
		return "", errorf(ErrorCodeInvalidArgument, "order must not be nil")
	}
	items := order.LineItems
	if items == nil {
		items = []LineItem{}
	}
	payload := canonicalOrderDigestInput{
		MerchantName:        strings.TrimSpace(order.MerchantName),
		MerchantDomain:      strings.ToLower(strings.TrimSpace(order.MerchantDomain)),
		MerchantMCC:         strings.TrimSpace(order.MerchantMCC),
		Currency:            strings.ToUpper(strings.TrimSpace(order.Currency)),
		LineItems:           items,
		SubtotalMinor:       order.SubtotalMinor,
		ShippingMinor:       order.ShippingMinor,
		TaxMinor:            order.TaxMinor,
		FeesMinor:           order.FeesMinor,
		TotalMinor:          order.TotalMinor,
		ToleranceBps:        order.ToleranceBps,
		MaxChargeMinor:      order.MaxChargeMinor,
		ShippingAddressHash: strings.TrimSpace(order.ShippingAddressHash),
		ReturnPolicySummary: strings.TrimSpace(order.ReturnPolicySummary),
		CheckoutMode:        strings.TrimSpace(order.CheckoutMode),
		CheckoutURL:         strings.TrimSpace(order.CheckoutURL),
	}
	digest, err := configcontrol.CanonicalSHA256(payload)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidArgument, "compute order digest", err)
	}
	return digest, nil
}

func ComputeMaxChargeMinor(totalMinor int64, toleranceBps int) (int64, error) {
	if totalMinor <= 0 {
		return 0, errorf(ErrorCodeInvalidArgument, "total_minor must be positive")
	}
	if toleranceBps < 0 || toleranceBps > 500 {
		return 0, errorf(ErrorCodeInvalidArgument, "tolerance_bps must be between 0 and 500")
	}
	if toleranceBps == 0 {
		return totalMinor, nil
	}
	bps := int64(toleranceBps)
	if totalMinor > (math.MaxInt64-9999)/bps {
		return 0, errorf(ErrorCodeInvalidArgument, "total_minor overflow computing tolerance cap")
	}
	extra := (totalMinor*bps + 9999) / 10000
	if math.MaxInt64-totalMinor < extra {
		return 0, errorf(ErrorCodeInvalidArgument, "max_charge_minor overflow")
	}
	return totalMinor + extra, nil
}

func NormalizeMerchantDomain(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errorf(ErrorCodeInvalidArgument, "merchant_domain is required")
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	if err := egress.ValidateBaseURL(candidate); err != nil {
		return "", wrapError(ErrorCodeInvalidArgument, "invalid merchant_domain", err)
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidArgument, "invalid merchant_domain", err)
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" {
		return "", errorf(ErrorCodeInvalidArgument, "merchant_domain host must not be empty")
	}
	return host, nil
}

func ValidateCheckoutURL(rawURL, expectedDomain string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", errorf(ErrorCodeInvalidArgument, "checkout_url must be a valid HTTPS URL without credentials")
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if expectedDomain != "" && host != expectedDomain && !strings.HasSuffix(host, "."+expectedDomain) {
		return "", errorf(ErrorCodeOrderMismatch, "checkout_url host does not match merchant_domain")
	}
	return trimmed, nil
}
