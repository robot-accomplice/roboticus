// Code organization: part of package daemon, split from daemon_phases_tools.go. This file wires
// the mail tools to one mail.Service set per configured mail account (KOP-293 gap 2).
package daemon

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/mail"
	"roboticus/internal/mail/maildb"
	"roboticus/internal/mailruntime"
)

// mailAccountServices are the services of one mail account. A field is nil when the account
// has no server for it (no SMTP host: no sender; no IMAP host: no mailbox or drafter).
type mailAccountServices struct {
	sender, mailbox, drafter *mail.Service
}

// newMailAccountServices builds the services of one account. Each account keeps its threads
// under its own name in the shared thread store, and all accounts share the send outbox ledger:
// the send_email key holds the account, so two accounts never collide in it.
func newMailAccountServices(name string, cfg mail.Config, store *db.Store) mailAccountServices {
	threads := maildb.NewThreads(store, name)
	var s mailAccountServices
	if cfg.SMTPHost != "" {
		s.sender = mail.NewService(cfg)
		if outbox := maildb.NewLedger(store); outbox != nil {
			s.sender.SetSendLedger(outbox)
		}
		if threads != nil {
			s.sender.SetThreadStore(threads)
		}
	}
	if cfg.IMAPHost != "" {
		s.mailbox = mail.NewService(cfg)
		// The drafter has its own Service that reads the thread store, so a draft reply threads
		// like a sent one. A draft is not recorded there: nothing was sent.
		s.drafter = mail.NewService(cfg)
		if threads != nil {
			s.drafter.SetThreadStore(threads)
		}
	}
	return s
}

// servicesAs returns the non-nil service that pick selects from each account, as the tool's
// interface type. A nil *mail.Service is left out: stored in an interface it is not == nil, and
// the tool's "not configured" check would pass it on to a nil-pointer call.
func servicesAs[T any](accounts map[string]mailAccountServices, pick func(mailAccountServices) *mail.Service) map[string]T {
	out := make(map[string]T, len(accounts))
	for name, s := range accounts {
		if svc := pick(s); svc != nil {
			out[name] = any(svc).(T)
		}
	}
	return out
}

// primaryAs returns svc as the interface T, or the zero (nil) T when svc is nil.
func primaryAs[T any](svc *mail.Service) T {
	var zero T
	if svc == nil {
		return zero
	}
	return any(svc).(T)
}

// registerMailTools registers the mail tools for the primary account and each account in
// channels.email.accounts. The "account" tool argument selects the account. A tool is
// registered when at least one account has the server it needs. An account whose config
// fails to load is skipped with a boot advisory that names it, so the other accounts still work.
func registerMailTools(tools *agent.ToolRegistry, emailCfg *core.EmailConfig, store *db.Store, ks *keystore.Keystore, operatorEmails []core.OperatorEmail) {
	var primary mailAccountServices
	aliasCandidates := map[string]string{}
	aliasAmbiguous := map[string]bool{}
	recordAlias := func(accountName, raw string) {
		key := strings.ToLower(strings.TrimSpace(raw))
		if key == "" || key == accountName {
			return
		}
		if prev, exists := aliasCandidates[key]; exists && prev != accountName {
			aliasAmbiguous[key] = true
			return
		}
		aliasCandidates[key] = accountName
	}
	if cfg, err := mailruntime.ConfigFromCore(emailCfg, ks); err != nil {
		skipMailAccount(core.EmailPrimaryAccountName, err)
	} else {
		primary = newMailAccountServices("", cfg, store)
		recordAlias(core.EmailPrimaryAccountName, cfg.FromAddress)
		recordAlias(core.EmailPrimaryAccountName, cfg.Username)
	}
	others := make(map[string]mailAccountServices, len(emailCfg.Accounts))
	for _, name := range slices.Sorted(maps.Keys(emailCfg.Accounts)) {
		cfg, err := mailruntime.AccountConfigFromCore(name, emailCfg.Accounts[name], ks)
		if err != nil {
			skipMailAccount(name, err)
			continue
		}
		others[name] = newMailAccountServices(name, cfg, store)
		recordAlias(name, cfg.FromAddress)
		recordAlias(name, cfg.Username)
	}
	aliases := make(map[string]string, len(aliasCandidates))
	for k, v := range aliasCandidates {
		if !aliasAmbiguous[k] {
			aliases[k] = v
		}
	}

	senderOf := func(s mailAccountServices) *mail.Service { return s.sender }
	mailboxOf := func(s mailAccountServices) *mail.Service { return s.mailbox }
	drafterOf := func(s mailAccountServices) *mail.Service { return s.drafter }

	// send_email (KOP-293 gap 7). RiskDangerous, so every send goes through the approval gate.
	if send := (&agenttools.SendEmailTool{
		Sender:         primaryAs[agenttools.MailSender](primary.sender),
		Accounts:       servicesAs[agenttools.MailSender](others, senderOf),
		AccountAliases: aliases,
		OperatorEmails: operatorEmails,
	}); send.Sender != nil || len(send.Accounts) > 0 {
		tools.Register(send)
	}

	mbx := primaryAs[agenttools.Mailbox](primary.mailbox)
	mbxAccounts := servicesAs[agenttools.Mailbox](others, mailboxOf)
	if mbx == nil && len(mbxAccounts) == 0 {
		return
	}
	// Read-only inbox summary. It fetches with BODY.PEEK, so it never marks mail seen.
	tools.Register(&agenttools.EmailInboxTool{
		Reader:         primaryAs[agenttools.InboxReader](primary.mailbox),
		Accounts:       servicesAs[agenttools.InboxReader](others, mailboxOf),
		AccountAliases: aliases,
	})
	// Folder tools (KOP-293 gap 5). Reads use EXAMINE and BODY.PEEK; move and archive are
	// RiskDangerous, so they go through the approval gate.
	tools.Register(&agenttools.SearchMailTool{Mailbox: mbx, Accounts: mbxAccounts, AccountAliases: aliases})
	tools.Register(&agenttools.ReadMailTool{Mailbox: mbx, Accounts: mbxAccounts, AccountAliases: aliases})
	tools.Register(&agenttools.ListMailFoldersTool{Mailbox: mbx, Accounts: mbxAccounts, AccountAliases: aliases})
	tools.Register(&agenttools.MoveMailTool{Mailbox: mbx, Accounts: mbxAccounts, AccountAliases: aliases})
	tools.Register(&agenttools.ArchiveMailTool{Mailbox: mbx, Accounts: mbxAccounts, AccountAliases: aliases})
	// draft_email (KOP-293 gap 6). RiskDangerous: it writes into the operator's mailbox.
	tools.Register(&agenttools.DraftEmailTool{
		Drafter:        primaryAs[agenttools.MailDrafter](primary.drafter),
		Accounts:       servicesAs[agenttools.MailDrafter](others, drafterOf),
		AccountAliases: aliases,
	})
}

// skipMailAccount reports a mail account whose config failed to load. The tools phase runs with
// logging suppressed, so the report goes through bootAdvisory, not a bare log call.
func skipMailAccount(name string, err error) {
	msg := fmt.Sprintf("mail account %s skipped: %v", name, err)
	bootAdvisory(msg, func() {
		log.Warn().Str("mail_account", name).Err(err).Msg("mail account skipped: its mail tools are not available")
	})
}

// operatorEmails reads the operator's own addresses for send_email. A profile that does not load
// gives none; the prompt phase loads the same profile and reports the error to the operator.
func operatorEmails(workspace string) []core.OperatorEmail {
	op, err := core.LoadOperatorConfig(workspace, "")
	if err != nil {
		return nil
	}
	return op.Identity.Emails
}
