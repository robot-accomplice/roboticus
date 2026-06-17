package wallet

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	corewallet "roboticus/internal/wallet"
)

var importKeyFile string

var walletImportCmd = &cobra.Command{
	Use:   "import",
	Short: "Import your own wallet private key (self-custody)",
	Long: `Import a user-supplied secp256k1 private key so the agent signs from YOUR
wallet rather than a roboticus-generated one.

The key is read from a file (--key-file) or piped via stdin — never from the
command line, so it is not written to your shell history. It is stored encrypted
with a keystore-managed passphrase. roboticus keeps no copy of your key beyond
the encrypted file at wallet.path.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		if strings.TrimSpace(cfg.Wallet.Path) == "" {
			return fmt.Errorf("wallet import: no wallet.path configured")
		}

		ks, err := core.OpenKeystoreMachineForConfig(&cfg)
		if err != nil {
			return fmt.Errorf("wallet import: open keystore: %w", err)
		}
		if !ks.IsUnlocked() {
			return fmt.Errorf("wallet import: keystore is locked — cannot manage the wallet passphrase")
		}

		// Resolve the wallet encryption passphrase: reuse the keystore's if one
		// exists, otherwise generate and persist a fresh one.
		passphrase := ks.GetOrEmpty("wallet_passphrase")
		if passphrase == "" {
			passphrase, err = corewallet.GeneratePassphrase()
			if err != nil {
				return fmt.Errorf("wallet import: generate passphrase: %w", err)
			}
			if err := ks.Set("wallet_passphrase", passphrase); err != nil {
				return fmt.Errorf("wallet import: store passphrase: %w", err)
			}
			if err := ks.Save(); err != nil {
				return fmt.Errorf("wallet import: persist keystore: %w", err)
			}
		}

		key, err := readImportKey(cmd)
		if err != nil {
			return err
		}

		cmdutil.PrintSection("Wallet · import (self-custody)")
		w, err := corewallet.ImportPrivateKey(corewallet.WalletConfig{
			Path:       cfg.Wallet.Path,
			ChainID:    int64(cfg.Wallet.ChainID),
			RPCURL:     cfg.Wallet.RPCURL,
			Passphrase: passphrase,
		}, key)
		if err != nil {
			return err
		}
		cmdutil.PrintOK("imported — the agent will sign from your wallet")
		cmdutil.PrintNote("address: %s", w.Address())
		cmdutil.PrintNote("self-custody: roboticus stores only the encrypted key at %s", cfg.Wallet.Path)
		return nil
	},
}

// readImportKey reads the private key from --key-file when set, otherwise from
// stdin. Both keep the key off the command line and out of shell history.
func readImportKey(cmd *cobra.Command) (string, error) {
	if importKeyFile != "" {
		data, err := os.ReadFile(importKeyFile)
		if err != nil {
			return "", fmt.Errorf("wallet import: read key file: %w", err)
		}
		key := strings.TrimSpace(string(data))
		if key == "" {
			return "", fmt.Errorf("wallet import: key file %s is empty", importKeyFile)
		}
		return key, nil
	}
	data, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", fmt.Errorf("wallet import: read key from stdin: %w", err)
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("wallet import: no private key provided (use --key-file or pipe it via stdin)")
	}
	return key, nil
}

func init() {
	walletImportCmd.Flags().StringVar(&importKeyFile, "key-file", "", "path to a file containing the private key (avoids shell history)")
	walletCmd.AddCommand(walletImportCmd)
}
