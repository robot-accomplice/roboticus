package llm

import (
	"context"

	"github.com/rs/zerolog/log"
)

// completePreparedWithRetries runs a prepared inference call and retries the same target once
// when the provider rejects a part of the request it cannot take:
//   - for no-escalate (direct measurement) requests rejected for unsupported structured tools,
//     without tools, so the benchmark measures the model instead of a pre-call eligibility failure;
//   - for a request rejected for an image part, with each image replaced by imageNotShownNote, and
//     the client remembers the route cannot read images (2026-12-07: a photo stayed in
//     history and every later turn failed on it).
//
// It returns the request body that produced the returned result so a failed
// attempt's diagnostic record carries the EXACT bytes the provider rejected —
// in the no-tools retry case that is the re-prepared body, not the original.
// Behavior-preserving extraction from completeWithFallback.
func completePreparedWithRetries(ctx context.Context, client *Client, req *Request, pm providerModel, inferReq Request, prepared *preparedRequest) (*Response, []byte, []byte, error) {
	requestBody := prepared.body
	resp, rawResponse, err := client.completePrepared(ctx, prepared, inferReq.Model, inferReq.ModelCallTimeout)
	if err != nil && req.NoEscalate && len(inferReq.Tools) > 0 && requestRejectedUnsupportedTools(err, rawResponse) {
		log.Info().Str("provider", pm.provider).Str("model", pm.model).Int("tools", len(inferReq.Tools)).Msg("provider rejected structured tools during direct measurement; retrying same target without tools")
		retryReq := inferReq
		retryReq.Tools = nil
		retryPrepared, prepErr := client.prepareRequest(&retryReq, client.shouldStreamComplete())
		if prepErr != nil {
			return resp, nil, requestBody, prepErr
		}
		requestBody = retryPrepared.body
		resp, rawResponse, err = client.completePrepared(ctx, retryPrepared, retryReq.Model, retryReq.ModelCallTimeout)
	}
	if err != nil && requestContainsImageContent(&inferReq) && imageInputRejected(err.Error()+string(rawResponse)) {
		client.images.markRejected()
		log.Warn().Str("provider", pm.provider).Str("model", pm.model).Msg("provider cannot read images; retrying same target with each image replaced by a note")
		retryReq := inferReq
		retryReq.Messages = replaceImageContentWithNote(inferReq.Messages)
		retryPrepared, prepErr := client.prepareRequest(&retryReq, client.shouldStreamComplete())
		if prepErr != nil {
			return resp, nil, requestBody, prepErr
		}
		requestBody = retryPrepared.body
		resp, rawResponse, err = client.completePrepared(ctx, retryPrepared, retryReq.Model, retryReq.ModelCallTimeout)
	}
	return resp, rawResponse, requestBody, err
}
