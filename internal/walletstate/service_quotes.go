// Code organization: part of package walletstate, split from state.go by responsibility to honor the ~500-line cap.

package walletstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

var (
	// ErrUnknownService marks a quote request for a service the server does not sell.
	ErrUnknownService = errors.New("unknown service")
	// ErrInvalidRequester marks a quote request with a missing or oversized requester.
	ErrInvalidRequester = errors.New("invalid requester")
	// ErrNoRecipientWallet marks a quote that cannot be issued because the agent
	// has no wallet address to receive the payment.
	ErrNoRecipientWallet = errors.New("no agent wallet address to receive payment")
)

// maxRequesterLen matches the Rust original's bound on the requester field.
const maxRequesterLen = 64

// quoteSource labels the audit event written when a quote is issued.
const quoteSource = "api"

// ServiceOffer is one entry in the server-side price list. The price is the
// only source of a quoted amount: a client never sets it.
type ServiceOffer struct {
	ID          string
	Name        string
	Description string
	PriceUSDC   float64
}

// serviceCatalog ports the Rust default catalog.
var serviceCatalog = map[string]ServiceOffer{
	"geopolitical-sitrep-verified": {
		ID:          "geopolitical-sitrep-verified",
		Name:        "Geopolitical Sitrep (Verified)",
		Description: "Collects current web sources, applies veracity checks, and returns a concise sitrep.",
		PriceUSDC:   0.25,
	},
}

// ServiceQuote is the quote issued to a requester.
type ServiceQuote struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	ServiceID    string  `json:"service_id"`
	QuotedAmount float64 `json:"quoted_amount"`
	Currency     string  `json:"currency"`
	Recipient    string  `json:"recipient"`
}

// CreateServiceQuote issues a quote priced from the server-side catalog and
// payable to the agent's own wallet. The quote row and its audit event are
// written in one transaction.
func CreateServiceQuote(ctx context.Context, store *db.Store, serviceID, requester string) (ServiceQuote, error) {
	if store == nil {
		return ServiceQuote{}, errors.New("service task database unavailable")
	}
	offer, ok := serviceCatalog[strings.TrimSpace(serviceID)]
	if !ok {
		return ServiceQuote{}, fmt.Errorf("%w: %q", ErrUnknownService, serviceID)
	}
	requester = strings.TrimSpace(requester)
	if requester == "" || len(requester) > maxRequesterLen {
		return ServiceQuote{}, fmt.Errorf("%w: must be 1-%d characters", ErrInvalidRequester, maxRequesterLen)
	}
	wallet, err := ReadAddress(ctx, store)
	if err != nil {
		return ServiceQuote{}, err
	}
	recipient := strings.TrimSpace(wallet.Address)
	if recipient == "" {
		return ServiceQuote{}, ErrNoRecipientWallet
	}

	quote := ServiceQuote{
		ID:           db.NewID(),
		Status:       StatusQuoted,
		ServiceID:    offer.ID,
		QuotedAmount: offer.PriceUSDC,
		Currency:     DefaultCurrency,
		Recipient:    recipient,
	}
	err = store.InTx(ctx, func(tx *sql.Tx) error {
		if err := db.NewServiceRequestsRepository(tx).Create(ctx, db.ServiceRequestRow{
			ID: quote.ID, ServiceID: quote.ServiceID, Requester: requester,
			Status: quote.Status, QuotedAmount: quote.QuotedAmount, Currency: quote.Currency,
			Recipient: quote.Recipient,
		}); err != nil {
			return err
		}
		created := db.ServiceTransitionState{QuotedAmount: quote.QuotedAmount, Recipient: quote.Recipient}
		return db.NewServiceRequestEventsRepository(tx).Append(ctx,
			serviceEvent(quote.ID, created, StatusQuoted, db.ServiceEventAccepted, "quote issued", ServiceTaskTransition{Source: quoteSource}))
	})
	if err != nil {
		return ServiceQuote{}, err
	}
	return quote, nil
}
