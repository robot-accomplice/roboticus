package routes

import (
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/walletstate"
)

// GetWalletBalance returns cached on-chain wallet balances.
// Balances are periodically refreshed by the daemon's wallet poller.
func GetWalletBalance(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		balance, err := walletstate.ReadBalance(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query wallet balance")
			return
		}
		writeJSON(w, http.StatusOK, balance)
	}
}

// GetWalletAddress returns wallet address from the identity table.
func GetWalletAddress(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		address, err := walletstate.ReadAddress(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query wallet address")
			return
		}
		writeJSON(w, http.StatusOK, address)
	}
}

// GetSwaps returns swap service tasks via repository.
func GetSwaps(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svcRepo := db.NewServiceRequestsRepository(store)
		tasks, err := svcRepo.ListByServicePattern(r.Context(), "%swap%", 20)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query swap tasks")
			return
		}
		if tasks == nil {
			tasks = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"swap_tasks": tasks})
	}
}

// GetTaxPayouts returns tax payout tasks via repository.
func GetTaxPayouts(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		svcRepo := db.NewServiceRequestsRepository(store)
		tasks, err := svcRepo.ListByServicePattern(r.Context(), "%tax%", 20)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query tax tasks")
			return
		}
		if tasks == nil {
			tasks = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"tax_tasks": tasks})
	}
}
