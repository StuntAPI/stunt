package conformance

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
	pub "google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/option"
	"stuntapi.com/stunt/examples/store-payments/fixtures"
)

func TestGooglePlayPublisherConformance(t *testing.T) {
	const pkg = "test.example.store"
	const adapter = "google-play-publisher-style"
	base := Boot(t, adapter)
	dir := t.TempDir()
	if err := fixtures.Generate(dir, "00000000-0000-4000-8000-000000000001", time.Now()); err != nil {
		t.Fatal(err)
	}
	seed := func(name string) {
		t.Helper()
		f, err := os.Open(filepath.Join(dir, "play-"+name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		req, err := http.NewRequestWithContext(t.Context(), "PUT", base+"/_stunt/"+pkg, f)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Stunt-Fixture", "1")
		req.Header.Set("Content-Type", "application/json")
		resp, err := HTTPClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
	}
	key, err := os.ReadFile(filepath.Join(dir, "play-client.pem"))
	if err != nil {
		t.Fatal(err)
	}
	// Both transports stay on loopback. Preserve the signed OAuth audience.
	config := jwt.Config{Email: "publisher@example.test", PrivateKey: key, Scopes: []string{pub.AndroidpublisherScope}, TokenURL: "https://oauth2.googleapis.com/token"}
	local := RewriteClient(t, base)
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, local)
	client := config.Client(ctx)
	client.Transport.(*oauth2.Transport).Base = local.Transport
	api, err := pub.NewService(ctx, option.WithHTTPClient(client), option.WithEndpoint(base+"/"))
	if err != nil {
		t.Fatal(err)
	}
	p := api.Purchases
	seed("single")
	if err := p.Products.Consume(pkg, "coins", "coins-token").Do(); err != nil {
		t.Fatal(err)
	}
	sale, err := p.Productsv2.Getproductpurchasev2(pkg, "coins-token").Do()
	if err != nil || sale.AcknowledgementState != "ACKNOWLEDGEMENT_STATE_ACKNOWLEDGED" || sale.ProductLineItem[0].ProductOfferDetails.ConsumptionState != "CONSUMPTION_STATE_CONSUMED" {
		t.Fatalf("consumption not visible: %v", err)
	}
	Record(t, "google-api-go-client", "google-play-publisher-style", "JWT grant and consumption read back through ProductPurchaseV2")
	seed("active")
	sub, err := p.Subscriptionsv2.Get(pkg, "sub-token").Do()
	if err != nil {
		t.Fatal(err)
	}
	preview, err := p.Subscriptionsv2.Defer(pkg, "sub-token", &pub.DeferSubscriptionPurchaseRequest{DeferralContext: &pub.DeferralContext{Etag: sub.Etag, DeferDuration: "86400s", ValidateOnly: true}}).Do()
	if err != nil || len(preview.ItemExpiryTimeDetails) != 2 {
		t.Fatalf("invalid deferral preview: %v", err)
	}
	_, err = p.Subscriptionsv2.Revoke(pkg, "sub-token", &pub.RevokeSubscriptionPurchaseRequest{RevocationContext: &pub.RevocationContext{ProratedRefund: &pub.RevocationContextProratedRefund{}}}).Do()
	if err != nil {
		t.Fatal(err)
	}
	orders, err := api.Orders.Batchget(pkg).OrderIds("order-2", "order-1").Do()
	if err != nil || len(orders.Orders) != 2 {
		t.Fatalf("invalid batch: %v", err)
	}
	order := orders.Orders[0]
	if order.State != "PARTIALLY_REFUNDED" || len(order.OrderHistory.PartialRefundEvents) != 1 || order.OrderHistory.PartialRefundEvents[0].RefundDetails.Total.Units < 1 {
		t.Fatal("missing prorated refund")
	}
	Record(t, "google-api-go-client", "google-play-publisher-style", "Preview deferral and reconcile prorated revocation via Orders.Batchget")
}
