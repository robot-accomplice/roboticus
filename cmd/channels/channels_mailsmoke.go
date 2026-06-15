// Code organization: part of package channels, split from channels.go (~500-line cap).
package channels

import (
	"context"
	"fmt"
	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
	"roboticus/internal/mail"
	"roboticus/internal/mailruntime"
	"strings"
	"time"
)

type mailSmokeResult struct {
	Configured bool              `json:"configured"`
	Enabled    bool              `json:"enabled"`
	Protocol   string            `json:"protocol"`
	Endpoints  map[string]string `json:"endpoints"`
	Credential string            `json:"credential"`
	Send       *mailSendEvidence `json:"send,omitempty"`
	Receive    *mailPollEvidence `json:"receive,omitempty"`
	Error      string            `json:"error,omitempty"`
	Note       string            `json:"note"`
}

type mailSendEvidence struct {
	Attempted bool   `json:"attempted"`
	Recipient string `json:"recipient"`
	Sent      bool   `json:"sent"`
	Error     string `json:"error,omitempty"`
}

type mailPollEvidence struct {
	Attempted      bool                  `json:"attempted"`
	IMAPSearch     string                `json:"imap_search,omitempty"`
	SubjectFilter  string                `json:"subject_filter,omitempty"`
	Searched       int                   `json:"searched,omitempty"`
	SkippedSender  int                   `json:"skipped_sender,omitempty"`
	SkippedSubject int                   `json:"skipped_subject,omitempty"`
	SampleSubjects []string              `json:"sample_subjects,omitempty"`
	Received       int                   `json:"received"`
	Messages       []mailMessageEvidence `json:"messages,omitempty"`
	Error          string                `json:"error,omitempty"`
}

type mailMessageEvidence struct {
	ID       string `json:"id"`
	From     string `json:"from"`
	Subject  string `json:"subject"`
	Protocol string `json:"protocol,omitempty"`
}

type mailSmokeRunOptions struct {
	protocol      string
	poll          bool
	sendTo        string
	subject       string
	subjectFilter string
	body          string
	imapSearch    string
	timeout       time.Duration
}

func runMailSmoke(ctx context.Context, opts mailSmokeRunOptions) (mailSmokeResult, error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return mailSmokeResult{}, err
	}
	if !opts.poll && strings.TrimSpace(opts.sendTo) == "" {
		return mailSmokeResult{}, fmt.Errorf("mail smoke requires --poll, --send-to, or both")
	}
	if cfg.Channels.Email == nil {
		return mailSmokeResult{Configured: false, Note: mailSmokeNote()}, nil
	}
	ks, err := core.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return mailSmokeResult{}, fmt.Errorf("open keystore: %w", err)
	}
	mailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, cfg.Security.Filesystem.DenyOnEmptyAllowlist, ks)
	if err != nil {
		return mailSmokeResult{}, err
	}
	mailCfg, err = mailruntime.ForceReceiveProtocol(mailCfg, opts.protocol)
	if err != nil {
		return mailSmokeResult{}, err
	}
	protocol := effectiveMailProtocol(mailCfg)
	result := mailSmokeResult{
		Configured: true,
		Enabled:    cfg.Channels.Email.Enabled,
		Protocol:   protocol,
		Endpoints:  mailEndpoints(mailCfg),
		Credential: mailCredentialState(mailCfg),
		Note:       mailSmokeNote(),
	}
	if !cfg.Channels.Email.Enabled {
		result.Error = "channels.email is configured but disabled"
		return result, nil
	}

	timeout := opts.timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	svc := mail.NewService(mailCfg)
	if strings.TrimSpace(opts.sendTo) != "" {
		result.Send = &mailSendEvidence{Attempted: true, Recipient: opts.sendTo}
		err := svc.Send(ctx, mail.OutboundMessage{
			To:   strings.TrimSpace(opts.sendTo),
			Body: opts.body,
			Metadata: map[string]any{
				"subject": opts.subject,
			},
		})
		if err != nil {
			result.Send.Error = err.Error()
		} else {
			result.Send.Sent = true
		}
	}
	if opts.poll {
		result.Receive = &mailPollEvidence{
			Attempted:     true,
			IMAPSearch:    strings.TrimSpace(opts.imapSearch),
			SubjectFilter: strings.TrimSpace(opts.subjectFilter),
		}
		report, err := svc.PollOnceWithOptions(ctx, mail.PollOptions{
			IMAPSearch:      opts.imapSearch,
			SubjectContains: opts.subjectFilter,
			MarkSeen:        strings.TrimSpace(opts.subjectFilter) == "",
		})
		result.Receive.Searched = report.Searched
		result.Receive.SkippedSender = report.SkippedSender
		result.Receive.SkippedSubject = report.SkippedSubject
		result.Receive.SampleSubjects = report.SampleSubjects
		if err != nil {
			result.Receive.Error = err.Error()
		} else {
			for {
				msg, err := svc.Recv(ctx)
				if err != nil {
					result.Receive.Error = err.Error()
					break
				}
				if msg == nil {
					break
				}
				result.Receive.Received++
				result.Receive.Messages = append(result.Receive.Messages, mailMessageEvidence{
					ID:       msg.ID,
					From:     msg.From,
					Subject:  msg.Subject,
					Protocol: metadataString(msg.Metadata, "protocol"),
				})
			}
		}
	}
	return result, nil
}

func mailSmokeNote() string {
	return "live smoke only; use isolated config and test mailboxes, not production state"
}

func mailCredentialState(cfg mail.Config) string {
	switch {
	case cfg.OAuth2Token != "":
		return "oauth2_token_present"
	case cfg.Password != "":
		return "password_present"
	default:
		return "missing"
	}
}

func effectiveMailProtocol(cfg mail.Config) string {
	switch {
	case cfg.IMAPHost != "":
		return mailruntime.ProtocolIMAP
	case cfg.POP3Host != "":
		return mailruntime.ProtocolPOP3
	default:
		return "none"
	}
}

func mailEndpoints(cfg mail.Config) map[string]string {
	endpoints := make(map[string]string)
	if cfg.IMAPHost != "" {
		endpoints[mailruntime.ProtocolIMAP] = fmt.Sprintf("%s:%d", cfg.IMAPHost, cfg.IMAPPort)
	}
	if cfg.POP3Host != "" {
		endpoints[mailruntime.ProtocolPOP3] = fmt.Sprintf("%s:%d", cfg.POP3Host, cfg.POP3Port)
	}
	if cfg.SMTPHost != "" {
		endpoints["smtp"] = fmt.Sprintf("%s:%d", cfg.SMTPHost, cfg.SMTPPort)
	}
	return endpoints
}

func metadataString(metadata map[string]any, key string) string {
	if metadata == nil {
		return ""
	}
	value, _ := metadata[key].(string)
	return value
}
