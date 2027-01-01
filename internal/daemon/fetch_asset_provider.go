package daemon

import (
	"context"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/channel"
)

// fetchAssetTimeout bounds a single fetch_asset download.
const fetchAssetTimeout = 60 * time.Second

// fetchAssetProvider wires the fetch_asset tool to the SSRF-protected, size-capped
// channel MediaService, converting its DownloadedMedia into the tools-package
// FetchedAsset so the agent/tools packages never import the channel layer.
func fetchAssetProvider(ctx context.Context, url string, maxBytes int64) (*agenttools.FetchedAsset, error) {
	svc := channel.NewMediaService()
	if maxBytes > 0 {
		svc = channel.NewMediaServiceWithOptions(maxBytes, fetchAssetTimeout)
	}
	dm, err := svc.Download(ctx, url)
	if err != nil {
		return nil, err
	}
	return &agenttools.FetchedAsset{
		Data:        dm.Data,
		ContentType: dm.ContentType,
		Filename:    dm.Filename,
		SizeBytes:   dm.SizeBytes,
	}, nil
}
