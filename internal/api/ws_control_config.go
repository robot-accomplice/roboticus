// Code organization: part of package api, split from ws.go by responsibility to honor the ~500-line cap.
package api

import (
	"context"
	"errors"
	"roboticus/internal/agent/tools"
	"roboticus/internal/appstate"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/pluginstate"
	corewallet "roboticus/internal/wallet"
	"strings"
	"time"
)

// handleAppInstallControl installs an app package (by name) from the configured
// apps source as an isolated profile. The install is not hot-applied to the running
// daemon — the response tells the operator to start it with `serve --profile <name>`.
func handleAppInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	name := strings.TrimSpace(stringFromPatch(cmd.Patch, "name"))
	if name == "" {
		return controlErrorWithRequest("app.install.error", wsErrInvalidRequest, "app name is required", nil, requestID)
	}
	source := ""
	if cfg := deps.CurrentConfig(); cfg != nil {
		source = cfg.Apps.Source
	}
	res, err := appstate.InstallByName(ctx, appstate.InstallByNameOptions{
		Name:         name,
		Source:       source,
		ProfilesRoot: core.ProfilesRoot(),
		// The live registry, so MCP and plugin tools count. nil Tools passes a nil validator,
		// which appstate treats as fail-closed for any manifest that sets allowed_tools.
		ValidateToolName: liveToolNameValidator(deps.Tools),
	})
	if err != nil {
		return controlErrorWithRequest("app.install.error", "install_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicSkills) // apps surface in the skills/apps catalog topic
	}
	return ServerMessage{
		Type: "app.install.updated",
		Data: map[string]any{
			wsFieldRequestID: requestID,
			"status":         "installed",
			"name":           res.Name,
			"profile":        res.Name,
			"skills":         res.SkillsCount,
			"subagents":      res.SubagentsCount,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// liveToolNameValidator accepts a name only when it is registered in the running daemon's registry.
func liveToolNameValidator(reg *tools.Registry) func(string) error {
	if reg == nil {
		return nil
	}
	return func(name string) error {
		if reg.Get(name) == nil {
			return errors.New("not a registered tool")
		}
		return nil
	}
}

func handlePluginInstallControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	name, _ := cmd.Patch["name"].(string)
	sourcePath, _ := cmd.Patch["source_path"].(string)
	sourceURL, _ := cmd.Patch["source_url"].(string)
	sourceSubdir, _ := cmd.Patch["source_subdir"].(string)
	content, _ := cmd.Patch["content"].(string)
	var (
		result pluginstate.InstallResult
		err    error
	)
	if strings.TrimSpace(sourcePath) != "" || strings.TrimSpace(sourceURL) != "" || strings.TrimSpace(content) != "" {
		result, err = pluginstate.InstallPlugin(ctx, deps.CurrentConfig(), deps.Plugins, deps.Tools, deps.Embeddings, pluginstate.InstallRequest{
			Name:         name,
			Content:      content,
			SourcePath:   sourcePath,
			SourceURL:    sourceURL,
			SourceSubdir: sourceSubdir,
		})
	} else {
		result, err = pluginstate.InstallCatalogPlugin(ctx, deps.CurrentConfig(), deps.Plugins, deps.Tools, deps.Embeddings, name)
	}
	if err != nil {
		return controlErrorWithRequest("plugin.install.error", "install_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicPlugins)
		deps.Bus.NotifyTopicChanged(TopicSkills)
	}
	data := map[string]any{
		wsFieldRequestID: requestID,
		"status":         result.Status,
		"name":           result.Name,
		"path":           result.Path,
	}
	return ServerMessage{
		Type:      "plugin.install.updated",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleAgencyConfigControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	if len(cmd.Patch) == 0 {
		return controlError(wsEvtAgencyConfigError, "empty_patch", "agency control patch is empty", nil)
	}
	if _, ok := cmd.Patch["agency"]; !ok {
		return controlError(wsEvtAgencyConfigError, "invalid_patch", "agency control patch must contain the agency section", nil)
	}
	confirmed := cmd.ConfirmAuthority && strings.TrimSpace(cmd.ConfirmationText) == authorityConfirmation
	var store core.DBExecer
	if deps.Store != nil {
		store = deps.Store
	}
	path, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, effectiveWSConfigPath(deps), cmd.Patch, core.ConfigPatchOptions{
		ConfirmUnsafe:          cmd.ConfirmUnsafe,
		AllowAuthorityMutation: confirmed,
	})
	if err != nil {
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return controlError("agency.config.confirmation_required", "authority_confirmation_required", "authority-bearing agency/autonomy change requires explicit confirmation", authorityErr.Warnings)
		}
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlError("agency.config.confirmation_required", wsErrUnsafeConfirmRequired, wsMsgUnsafeConfirmRequired, unsafeErr.Warnings)
		}
		var validationErr *core.ConfigValidationError
		if errors.As(err, &validationErr) {
			return controlError(wsEvtAgencyConfigError, "validation_failed", validationErr.Error(), nil)
		}
		return controlError(wsEvtAgencyConfigError, wsErrApplyFailed, err.Error(), nil)
	}
	runtimeStatus := map[string]any{
		"status":               "not_applied",
		wsFieldRestartRequired: true,
	}
	if deps.ConfigHolder != nil || deps.Config != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			deps.StoreConfig(&loaded)
			if deps.ApplyAgencyRuntimeConfig != nil {
				runtimeStatus, err = deps.ApplyAgencyRuntimeConfig(ctx, loaded.Agency)
				if err != nil {
					return controlError(wsEvtAgencyConfigError, "runtime_apply_failed", err.Error(), nil)
				}
			}
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicAgency)
	}
	return ServerMessage{
		Type: "agency.config.updated",
		Data: map[string]any{
			"status":  "patched",
			"path":    path,
			"runtime": runtimeStatus,
		},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleConfigPatchControl(ctx context.Context, deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	var store core.DBExecer
	if deps.Store != nil {
		store = deps.Store
	}
	path, err := core.ApplyConfigPatchAtPathWithOptions(ctx, store, effectiveWSConfigPath(deps), cmd.Patch, core.ConfigPatchOptions{
		ConfirmUnsafe:          cmd.ConfirmUnsafe,
		AllowAuthorityMutation: false,
		AllowAuthoritySurface:  cmd.ConfirmAuthority,
	})
	if err != nil {
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlErrorWithRequest("config.patch.confirmation_required", wsErrUnsafeConfirmRequired, wsMsgUnsafeConfirmRequired, unsafeErr.Warnings, requestID)
		}
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return authorityControlError("config.patch", authorityErr, requestID)
		}
		var validationErr *core.ConfigValidationError
		if errors.As(err, &validationErr) {
			return controlErrorWithRequest("config.patch.error", "validation_failed", validationErr.Error(), nil, requestID)
		}
		return controlErrorWithRequest("config.patch.error", wsErrApplyFailed, err.Error(), nil, requestID)
	}
	if deps.ConfigHolder != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			deps.StoreConfig(&loaded)
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicRouting)
		deps.Bus.NotifyTopicChanged(TopicMCP)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "config.patch.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "patched", "path": path, wsFieldRestartRequired: true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleConfigRawUpdateControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	raw, _ := cmd.Patch["raw"].(string)
	// Serialize the raw overwrite against every other config writer (config_writer.go)
	// so it never interleaves with a concurrent OAuth persist / set_config write.
	var path string
	err := core.RunSerializedConfigWrite(context.Background(), func() error {
		p, e := core.WriteConfigRawToPathWithOptions(effectiveWSConfigPath(deps), []byte(raw), core.ConfigPatchOptions{
			ConfirmUnsafe:          cmd.ConfirmUnsafe,
			AllowAuthorityMutation: false,
			AllowAuthoritySurface:  cmd.ConfirmAuthority,
		})
		path = p
		return e
	})
	if err != nil {
		if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
			return controlErrorWithRequest("config.raw.confirmation_required", wsErrUnsafeConfirmRequired, wsMsgUnsafeConfirmRequired, unsafeErr.Warnings, requestID)
		}
		if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
			return authorityControlError("config.raw", authorityErr, requestID)
		}
		return controlErrorWithRequest("config.raw.error", wsErrApplyFailed, err.Error(), nil, requestID)
	}
	if deps.ConfigHolder != nil {
		if loaded, loadErr := core.LoadConfigFromFile(path); loadErr == nil {
			deps.StoreConfig(&loaded)
		}
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
	}
	return ServerMessage{
		Type:      "config.raw.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "patched", "path": path, wsFieldRestartRequired: true},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleKeystoreUnlockControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	data, err := configstate.KeystoreUnlockResult(deps.Keystore)
	if err != nil {
		return controlErrorWithRequest("keystore.unlock.error", "keystore_locked", err.Error(), nil, requestID)
	}
	data[wsFieldRequestID] = requestID
	return ServerMessage{
		Type:      "keystore.unlock.response",
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleProviderKeySetControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	provider := stringFromPatch(cmd.Patch, "provider")
	key := strings.TrimSpace(stringFromPatch(cmd.Patch, "key"))
	if deps.Keystore == nil {
		return controlErrorWithRequest(wsEvtProviderKeyError, wsErrKeystoreUnavailable, wsMsgKeystoreNotInitialized, nil, requestID)
	}
	if strings.TrimSpace(provider) == "" || key == "" {
		return controlErrorWithRequest(wsEvtProviderKeyError, wsErrInvalidRequest, "provider and key are required", nil, requestID)
	}
	secretName := core.CanonicalProviderKeystoreName(provider)
	if err := deps.Keystore.Set(secretName, key); err != nil {
		return controlErrorWithRequest(wsEvtProviderKeyError, "save_failed", err.Error(), nil, requestID)
	}
	// Re-arm redaction: a key added at runtime is resolvable and in use immediately, so it must
	// become scrubbable immediately too -- not at the next daemon restart.
	tools.RefreshRedactionFromKeystore(deps.Keystore)
	if err := deps.Keystore.Save(); err != nil {
		return controlErrorWithRequest(wsEvtProviderKeyError, "persist_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "provider.key.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "saved", "provider": provider, "key_ref": secretName},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleWalletKeyImportControl imports a user-supplied wallet private key
// (BYO/self-custody) into the encrypted keystore-backed wallet file. The key is
// taken from the control payload, never echoed back or logged; only the derived
// address is returned. It refuses to overwrite an existing wallet (ImportPrivateKey
// guards that) so funds in a prior key are never silently orphaned.
func handleWalletKeyImportControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	key := strings.TrimSpace(stringFromPatch(cmd.Patch, "key"))
	if deps.Keystore == nil {
		return controlErrorWithRequest(wsEvtWalletKeyError, wsErrKeystoreUnavailable, wsMsgKeystoreNotInitialized, nil, requestID)
	}
	if !deps.Keystore.IsUnlocked() {
		return controlErrorWithRequest(wsEvtWalletKeyError, "keystore_locked", "keystore is locked; unlock it before importing a wallet key", nil, requestID)
	}
	if key == "" {
		return controlErrorWithRequest(wsEvtWalletKeyError, wsErrInvalidRequest, "private key is required", nil, requestID)
	}
	cfg := deps.CurrentConfig()
	if cfg == nil || strings.TrimSpace(cfg.Wallet.Path) == "" {
		return controlErrorWithRequest(wsEvtWalletKeyError, "no_wallet_path", "no wallet.path configured", nil, requestID)
	}
	w, err := corewallet.ImportSelfCustodyKey(deps.Keystore, corewallet.WalletConfig{
		Path:    cfg.Wallet.Path,
		ChainID: int64(cfg.Wallet.ChainID),
		RPCURL:  cfg.Wallet.RPCURL,
	}, key)
	if err != nil {
		return controlErrorWithRequest(wsEvtWalletKeyError, "import_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicWallet)
	}
	return ServerMessage{
		Type:      "wallet.key.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "imported", "address": w.Address()},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleProviderKeyDeleteControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	provider := stringFromPatch(cmd.Patch, "provider")
	if deps.Keystore == nil {
		return controlErrorWithRequest(wsEvtProviderKeyError, wsErrKeystoreUnavailable, wsMsgKeystoreNotInitialized, nil, requestID)
	}
	removed := false
	for _, name := range core.ProviderKeystoreNames(provider) {
		if err := deps.Keystore.Delete(name); err == nil {
			removed = true
		}
	}
	if !removed {
		return controlErrorWithRequest(wsEvtProviderKeyError, "not_found", "provider key not found", nil, requestID)
	}
	if err := deps.Keystore.Save(); err != nil {
		return controlErrorWithRequest(wsEvtProviderKeyError, "persist_failed", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicConfig)
		deps.Bus.NotifyTopicChanged(TopicChannels)
	}
	return ServerMessage{
		Type:      "provider.key.updated",
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "removed", "provider": provider},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func handleBreakerResetControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	provider := strings.TrimSpace(stringFromPatch(cmd.Patch, "provider"))
	if deps.LLM == nil || deps.LLM.Breakers() == nil {
		return controlErrorWithRequest(wsEvtRoutingBreakerError, "llm_unavailable", "LLM breaker registry is unavailable", nil, requestID)
	}
	if provider == "" {
		// Route through the Service so the durable credit-trip record is cleared too
		// (registry-only ResetAll leaves a topped-up provider re-excluded on restart).
		count := deps.LLM.ResetAllBreakers()
		if deps.Bus != nil {
			deps.Bus.NotifyTopicChanged(TopicRouting)
			deps.Bus.NotifyTopicChanged(TopicBreakers)
		}
		return ServerMessage{
			Type:      wsEvtRoutingBreakerUpdated,
			Data:      map[string]any{wsFieldRequestID: requestID, "status": "reset", "count": count},
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
	}
	// Route through the Service so an operator reset clears the durable credit-trip.
	if err := deps.LLM.ResetBreaker(provider); err != nil {
		return controlErrorWithRequest(wsEvtRoutingBreakerError, "not_found", "provider breaker not found: "+provider, nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRouting)
		deps.Bus.NotifyTopicChanged(TopicBreakers)
	}
	return ServerMessage{
		Type:      wsEvtRoutingBreakerUpdated,
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "reset", "provider": provider},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// handleBreakerOpenControl force-opens (quarantines) one provider's breaker — an
// operator kill-switch to halt a runaway/flapping provider loop surgically
// without killing the daemon. Force-open is only cleared by an explicit reset
// (routing.breaker.reset), so the provider stays quarantined until the operator
// restores it. A provider is required (unlike reset, there is no "open all").
func handleBreakerOpenControl(deps WSHandlerDeps, cmd ControlCommand) ServerMessage {
	requestID, _ := cmd.Patch[wsFieldRequestID].(string)
	provider := strings.TrimSpace(stringFromPatch(cmd.Patch, "provider"))
	if deps.LLM == nil || deps.LLM.Breakers() == nil {
		return controlErrorWithRequest(wsEvtRoutingBreakerError, "llm_unavailable", "LLM breaker registry is unavailable", nil, requestID)
	}
	if provider == "" {
		return controlErrorWithRequest(wsEvtRoutingBreakerError, wsErrInvalidRequest, "a provider is required to quarantine (there is no open-all)", nil, requestID)
	}
	if err := deps.LLM.ForceOpenBreaker(provider); err != nil {
		return controlErrorWithRequest(wsEvtRoutingBreakerError, "not_found", err.Error(), nil, requestID)
	}
	if deps.Bus != nil {
		deps.Bus.NotifyTopicChanged(TopicRouting)
		deps.Bus.NotifyTopicChanged(TopicBreakers)
	}
	return ServerMessage{
		Type:      wsEvtRoutingBreakerUpdated,
		Data:      map[string]any{wsFieldRequestID: requestID, "status": "quarantined", "provider": provider},
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func controlError(messageType, code, detail string, warnings []string) ServerMessage {
	return controlErrorWithRequest(messageType, code, detail, warnings, "")
}

func controlErrorWithRequest(messageType, code, detail string, warnings []string, requestID string) ServerMessage {
	data := map[string]any{
		"status":   "error",
		"code":     code,
		"detail":   detail,
		"warnings": warnings,
	}
	if strings.TrimSpace(requestID) != "" {
		data[wsFieldRequestID] = requestID
	}
	return ServerMessage{
		Type:      messageType,
		Data:      data,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

// authorityControlError answers a refused authority change of the dashboard settings. A change of
// security, approvals, wallet or server.api_key alone may be confirmed and sent again with
// confirm_authority. An agency change may not: it goes through the agency panel's typed confirmation.
func authorityControlError(prefix string, err *core.AuthorityConfigChangeError, requestID string) ServerMessage {
	if err.Confirmable {
		return controlErrorWithRequest(prefix+".confirmation_required", "authority_confirmation_required",
			"this change alters what may act without the operator and requires explicit confirmation", err.Warnings, requestID)
	}
	return controlErrorWithRequest(prefix+".error", "authority_surface_required", err.Error(), err.Warnings, requestID)
}
