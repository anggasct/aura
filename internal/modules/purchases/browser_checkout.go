package purchases

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"
)

func buildPinnedCheckoutHosts(merchantDomain string, allowedPSPHosts []string) []string {
	hosts := make([]string, 0, 1+len(allowedPSPHosts))
	if norm := strings.ToLower(strings.TrimSpace(merchantDomain)); norm != "" {
		hosts = append(hosts, norm)
	}
	for _, h := range allowedPSPHosts {
		norm := strings.ToLower(strings.TrimSpace(h))
		if norm != "" && !slices.Contains(hosts, norm) {
			hosts = append(hosts, norm)
		}
	}
	return hosts
}

func snapshotOriginMatches(origin, expectedDomain string) bool {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" || expectedDomain == "" {
		return false
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	expected := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(expectedDomain), "."))
	return host == expected || strings.HasSuffix(host, "."+expected)
}

func (s *Service) executeBrowserCheckout(
	ctx context.Context,
	order *Order,
	card *IssuedCard,
) (*CheckoutConfirmation, *MismatchDelta, error) {
	if s.browser == nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "isolated browser checkout is not configured")
	}
	if strings.TrimSpace(order.CheckoutURL) == "" {
		return nil, nil, errorf(ErrorCodeInvalidArgument, "checkout_url is required for browser checkout")
	}
	pinnedHosts := buildPinnedCheckoutHosts(order.MerchantDomain, s.cfg.AllowedPSPHosts)
	sess, err := s.browser.OpenIsolatedCheckout(ctx, pinnedHosts)
	if err != nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "%s", scrubCardData("open isolated checkout browser: "+err.Error(), card.Credentials))
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Navigate(ctx, order.CheckoutURL); err != nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "%s", scrubCardData("navigate checkout url: "+err.Error(), card.Credentials))
	}
	snap, err := sess.ReadCheckoutSnapshot(ctx)
	if err != nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "%s", scrubCardData("read checkout page: "+err.Error(), card.Credentials))
	}
	if snap == nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "checkout snapshot was empty")
	}
	if delta := checkSnapshotAgainstOrder(order, snap); delta != nil {
		return nil, delta, errorf(ErrorCodeOrderMismatch, "checkout mismatch: %s", delta.Reason)
	}

	if snap.VerificationNeeded {
		if err := s.handleVerificationHandoff(ctx, order, snap.VerificationKind); err != nil {
			return nil, nil, err
		}
		resumed, waitErr := sess.WaitForVerification(ctx, time.Duration(s.cfg.VerificationTimeout))
		if waitErr != nil || resumed == nil || resumed.VerificationNeeded {
			return nil, nil, errorf(ErrorCodeVerificationRequired, "owner verification (%s) did not complete before timeout", snap.VerificationKind)
		}
		if delta := checkSnapshotAgainstOrder(order, resumed); delta != nil {
			return nil, delta, errorf(ErrorCodeOrderMismatch, "checkout mismatch after verification: %s", delta.Reason)
		}
	}

	if err := sess.InjectPaymentFields(ctx, card.Credentials); err != nil {
		return nil, nil, errorf(ErrorCodeCheckoutFailed, "%s", scrubCardData("inject payment fields: "+err.Error(), card.Credentials))
	}

	submitted, err := sess.SubmitCheckout(ctx)
	if err != nil {
		return &CheckoutConfirmation{
			Ambiguous:  true,
			RawSummary: scrubCardData(err.Error(), card.Credentials),
		}, nil, nil
	}
	if submitted == nil {
		return &CheckoutConfirmation{Ambiguous: true}, nil, nil
	}

	if submitted.VerificationNeeded {
		if err := s.handleVerificationHandoff(ctx, order, submitted.VerificationKind); err != nil {
			return nil, nil, err
		}
		resumed, waitErr := sess.WaitForVerification(ctx, time.Duration(s.cfg.VerificationTimeout))
		if waitErr != nil || resumed == nil || resumed.VerificationNeeded {
			return nil, nil, errorf(ErrorCodeVerificationRequired, "owner verification (%s) required to complete payment", submitted.VerificationKind)
		}
		submitted = resumed
	}

	summary := scrubCardData(submitted.SummaryText, card.Credentials)
	if len(submitted.ScreenshotPNG) > 0 {
		submitted.ScreenshotPNG = scrubBytes(submitted.ScreenshotPNG, card.Credentials)
	}
	charged := submitted.TotalMinor
	if charged <= 0 {
		charged = order.TotalMinor
	}
	currency := strings.ToUpper(strings.TrimSpace(submitted.Currency))
	if currency == "" {
		currency = order.Currency
	}
	return &CheckoutConfirmation{
		MerchantOrderRef: submitted.MerchantOrderRef,
		ChargedMinor:     charged,
		Currency:         currency,
		RawSummary:       summary,
	}, nil, nil
}

func checkSnapshotAgainstOrder(order *Order, snap *BrowserCheckoutSnapshot) *MismatchDelta {
	obsDomain := strings.TrimSpace(snap.Origin)
	obsCurrency := strings.ToUpper(strings.TrimSpace(snap.Currency))
	base := &MismatchDelta{
		ExpectedTotalMinor:     order.TotalMinor,
		ExpectedMaxChargeMinor: order.MaxChargeMinor,
		ObservedTotalMinor:     snap.TotalMinor,
		ExpectedCurrency:       order.Currency,
		ObservedCurrency:       obsCurrency,
		ExpectedDomain:         order.MerchantDomain,
		ObservedDomain:         obsDomain,
		OutOfStock:             snap.OutOfStock,
	}
	if snap.OutOfStock {
		base.Reason = "item is out of stock"
		return base
	}
	if !snapshotOriginMatches(snap.Origin, order.MerchantDomain) {
		base.Reason = "merchant origin mismatch"
		return base
	}
	if obsCurrency != order.Currency {
		base.Reason = "currency mismatch"
		return base
	}
	if snap.TotalMinor <= 0 || snap.TotalMinor > order.MaxChargeMinor {
		base.Reason = "checkout total exceeds approved max_charge_minor"
		return base
	}
	return nil
}

func (s *Service) handleVerificationHandoff(ctx context.Context, order *Order, kind string) error {
	now := s.clock.Now().UTC()
	if err := s.store.UpdateOrderState(ctx, order.ID, OrderStatusAwaitingVerification, "", "", "", "", now); err != nil {
		return err
	}
	if s.notifier != nil {
		_ = s.notifier.NotifyOwner(ctx, &OwnerNotification{
			IdempotencyKey: "purchase:verify:" + order.ID + ":" + strings.TrimSpace(kind),
			Priority:       "urgent",
			Title:          "Verification needed for " + order.MerchantName,
			Body:           "Complete merchant/issuer verification (" + kind + ") in the Aura app to continue checkout.",
			OrderID:        order.ID,
			Kind:           "verification_required",
		})
	}
	return nil
}
