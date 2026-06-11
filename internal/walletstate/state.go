package walletstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

const (
	BaseChainID     = 8453
	DefaultCurrency = "USDC"
	DefaultNetwork  = "Base"
)

type Token struct {
	Symbol    string  `json:"symbol"`
	Name      string  `json:"name"`
	Balance   float64 `json:"balance"`
	Contract  string  `json:"contract"`
	Decimals  int     `json:"decimals"`
	IsNative  bool    `json:"is_native"`
	UpdatedAt string  `json:"updated_at"`
}

type Balance struct {
	Balance  float64 `json:"balance"`
	Currency string  `json:"currency"`
	Network  string  `json:"network"`
	ChainID  int     `json:"chain_id"`
	Tokens   []Token `json:"tokens"`
}

type Address struct {
	Address string `json:"address"`
	ChainID int    `json:"chain_id"`
	Network string `json:"network"`
}

type ServiceTaskTransition struct {
	PaymentTxHash string
	FailureReason string
}

func EmptyBalance() Balance {
	return Balance{
		Currency: DefaultCurrency,
		Network:  DefaultNetwork,
		ChainID:  BaseChainID,
		Tokens:   []Token{},
	}
}

func EmptyAddress() Address {
	return Address{
		ChainID: BaseChainID,
		Network: DefaultNetwork,
	}
}

func ReadBalance(ctx context.Context, store *db.Store) (Balance, error) {
	balance := EmptyBalance()
	if store == nil {
		return balance, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.NewRouteQueries(store).ListWalletBalances(ctx)
	if err != nil {
		if isMissingTableError(err) {
			return balance, nil
		}
		return balance, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var token Token
		if err := rows.Scan(
			&token.Symbol,
			&token.Name,
			&token.Balance,
			&token.Contract,
			&token.Decimals,
			&token.IsNative,
			&token.UpdatedAt,
		); err != nil {
			return balance, err
		}
		balance.Tokens = append(balance.Tokens, token)
		if token.Symbol == DefaultCurrency {
			balance.Balance = token.Balance
		}
	}
	if err := rows.Err(); err != nil {
		return balance, err
	}
	return balance, nil
}

func ReadAddress(ctx context.Context, store *db.Store) (Address, error) {
	address := EmptyAddress()
	if store == nil {
		return address, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var value string
	row := db.NewRouteQueries(store).GetIdentityValue(ctx, "wallet_address")
	if err := row.Scan(&value); err != nil {
		if errors.Is(err, sql.ErrNoRows) || isMissingTableError(err) {
			return address, nil
		}
		return address, err
	}
	address.Address = value
	return address, nil
}

func ReadSwaps(ctx context.Context, store *db.Store) (map[string]any, error) {
	tasks, err := readServiceTasks(ctx, store, "%swap%")
	if err != nil {
		return nil, err
	}
	return map[string]any{"swap_tasks": tasks}, nil
}

func ReadTaxPayouts(ctx context.Context, store *db.Store) (map[string]any, error) {
	tasks, err := readServiceTasks(ctx, store, "%tax%")
	if err != nil {
		return nil, err
	}
	return map[string]any{"tax_tasks": tasks}, nil
}

func TransitionServiceTask(ctx context.Context, store *db.Store, id, status string, transitions ...ServiceTaskTransition) (map[string]string, error) {
	if store == nil {
		return nil, errors.New("service task database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	status = strings.TrimSpace(status)
	if id == "" {
		return nil, fmt.Errorf("%w: id is required", db.ErrNoRowsAffected)
	}
	if status == "" {
		return nil, errors.New("service task status is required")
	}
	var transition ServiceTaskTransition
	if len(transitions) > 0 {
		transition = transitions[0]
	}
	transition.PaymentTxHash = strings.TrimSpace(transition.PaymentTxHash)
	transition.FailureReason = strings.TrimSpace(transition.FailureReason)
	if err := db.NewServiceRequestsRepository(store).UpdateStatusDetails(ctx, id, status, transition.PaymentTxHash, transition.FailureReason); err != nil {
		return nil, err
	}
	result := map[string]string{"id": id, "status": status}
	if transition.PaymentTxHash != "" {
		result["payment_tx_hash"] = transition.PaymentTxHash
	}
	if transition.FailureReason != "" {
		result["failure_reason"] = transition.FailureReason
	}
	return result, nil
}

func readServiceTasks(ctx context.Context, store *db.Store, pattern string) ([]map[string]any, error) {
	if store == nil {
		return []map[string]any{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tasks, err := db.NewServiceRequestsRepository(store).ListByServicePattern(ctx, pattern, 20)
	if err != nil {
		return nil, err
	}
	if tasks == nil {
		return []map[string]any{}, nil
	}
	return tasks, nil
}

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table")
}
