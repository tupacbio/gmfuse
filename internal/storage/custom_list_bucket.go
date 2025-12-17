// Copyright 2024 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/googlecloudplatform/gcsfuse/v3/internal/logger"
	"github.com/googlecloudplatform/gcsfuse/v3/internal/storage/gcs"
)

// CustomListAPIURL can be set at build time via -ldflags
// e.g., go build -ldflags "-X github.com/googlecloudplatform/gcsfuse/v3/internal/storage.CustomListAPIURL=https://your-api.com/api/v1/gcs/list"
var CustomListAPIURL string

// Environment variable names for the API key and URL
const (
	GMinerFuseAPIKeyEnv = "GMINER_FUSE_API_KEY"
	GMinerFuseAPIURLEnv = "GMINER_FUSE_API_URL" // Runtime override for CustomListAPIURL
)

// IsCustomListAPIEnabled returns true if custom list API mode is enabled.
// This requires both an API key and an API URL (either from env var or build flag).
func IsCustomListAPIEnabled() bool {
	if os.Getenv(GMinerFuseAPIKeyEnv) == "" {
		return false
	}
	// Check for URL from env var or build flag
	return os.Getenv(GMinerFuseAPIURLEnv) != "" || CustomListAPIURL != ""
}

// GetCustomListAPIURL returns the configured API URL, checking env var first, then build flag.
func GetCustomListAPIURL() string {
	if url := os.Getenv(GMinerFuseAPIURLEnv); url != "" {
		return url
	}
	return CustomListAPIURL
}

// customListBucket wraps a gcs.Bucket and intercepts ListObjects calls
// to route them through a custom API for access control.
type customListBucket struct {
	wrapped    gcs.Bucket
	apiURL     string
	apiKey     string
	httpClient *http.Client
}

// CustomListBucketConfig holds configuration for the custom list bucket
type CustomListBucketConfig struct {
	APIURL string
	APIKey string
}

// NewCustomListBucket creates a bucket wrapper that routes ListObjects calls
// through a custom API while delegating all other operations to the wrapped bucket.
//
// The custom API is expected to:
// 1. Accept a Bearer token (GMINER_FUSE_API_KEY) for authorization
// 2. Validate that the requesting user has access to the requested prefix
// 3. Proxy the request to GCS and return the response
//
// Returns an error if the API key is not provided.
func NewCustomListBucket(wrapped gcs.Bucket, config CustomListBucketConfig) (gcs.Bucket, error) {
	apiURL := config.APIURL
	if apiURL == "" {
		// Runtime env var takes precedence over build-time value
		apiURL = os.Getenv(GMinerFuseAPIURLEnv)
	}
	if apiURL == "" {
		apiURL = CustomListAPIURL // build-time fallback
	}
	if apiURL == "" {
		return nil, fmt.Errorf("custom list API URL not configured: set %s env var or CustomListAPIURL build flag", GMinerFuseAPIURLEnv)
	}

	apiKey := config.APIKey
	if apiKey == "" {
		apiKey = os.Getenv(GMinerFuseAPIKeyEnv)
	}
	if apiKey == "" {
		return nil, fmt.Errorf("custom list API key not provided: set %s environment variable", GMinerFuseAPIKeyEnv)
	}

	return &customListBucket{
		wrapped: wrapped,
		apiURL:  apiURL,
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}, nil
}

// listObjectsAPIRequest is the request body sent to the custom list API
type listObjectsAPIRequest struct {
	Bucket                   string `json:"bucket"`
	Prefix                   string `json:"prefix"`
	Delimiter                string `json:"delimiter"`
	IncludeTrailingDelimiter bool   `json:"includeTrailingDelimiter"`
	IncludeFoldersAsPrefixes bool   `json:"includeFoldersAsPrefixes"`
	ContinuationToken        string `json:"continuationToken,omitempty"`
	MaxResults               int    `json:"maxResults"`
	Projection               string `json:"projection"`
}

// listObjectsAPIResponse is the response body from the custom list API
type listObjectsAPIResponse struct {
	Objects           []minObjectJSON `json:"objects"`
	CollapsedRuns     []string        `json:"collapsedRuns"`
	ContinuationToken string          `json:"continuationToken"`
}

// minObjectJSON represents the JSON structure for MinObject
type minObjectJSON struct {
	Name            string            `json:"name"`
	Size            uint64            `json:"size"`
	Generation      int64             `json:"generation"`
	MetaGeneration  int64             `json:"metageneration"`
	Updated         time.Time         `json:"updated"`
	Finalized       time.Time         `json:"finalized,omitempty"`
	ContentEncoding string            `json:"contentEncoding,omitempty"`
	CRC32C          *uint32           `json:"crc32c,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
}

// ListObjects routes the request through the custom API for access control
func (b *customListBucket) ListObjects(ctx context.Context, req *gcs.ListObjectsRequest) (*gcs.Listing, error) {
	// Build the request body
	apiReq := listObjectsAPIRequest{
		Bucket:                   b.wrapped.Name(),
		Prefix:                   req.Prefix,
		Delimiter:                req.Delimiter,
		IncludeTrailingDelimiter: req.IncludeTrailingDelimiter,
		IncludeFoldersAsPrefixes: req.IncludeFoldersAsPrefixes,
		ContinuationToken:        req.ContinuationToken,
		MaxResults:               req.MaxResults,
		Projection:               req.ProjectionVal.String(),
	}

	reqBody, err := json.Marshal(apiReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal list request: %w", err)
	}

	// Create HTTP request
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.apiURL, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	// Set headers
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+b.apiKey)

	// Log the request (at debug level)
	logger.Debugf("CustomListBucket: calling %s for bucket=%s prefix=%s", b.apiURL, apiReq.Bucket, apiReq.Prefix)

	// Execute request
	resp, err := b.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("custom list API request failed: %w", err)
	}
	defer resp.Body.Close()

	// Read response body
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read custom list API response: %w", err)
	}

	// Check for errors
	if resp.StatusCode != http.StatusOK {
		// Handle specific error codes
		switch resp.StatusCode {
		case http.StatusForbidden:
			return nil, fmt.Errorf("access denied to prefix %q: %s", req.Prefix, string(respBody))
		case http.StatusNotFound:
			return nil, &gcs.NotFoundError{Err: fmt.Errorf("bucket or prefix not found: %s", string(respBody))}
		default:
			return nil, fmt.Errorf("custom list API returned status %d: %s", resp.StatusCode, string(respBody))
		}
	}

	// Parse response
	var apiResp listObjectsAPIResponse
	if err := json.Unmarshal(respBody, &apiResp); err != nil {
		return nil, fmt.Errorf("failed to unmarshal custom list API response: %w", err)
	}

	// Convert to gcs.Listing
	listing := &gcs.Listing{
		MinObjects:        make([]*gcs.MinObject, 0, len(apiResp.Objects)),
		CollapsedRuns:     apiResp.CollapsedRuns,
		ContinuationToken: apiResp.ContinuationToken,
	}

	for _, obj := range apiResp.Objects {
		minObj := &gcs.MinObject{
			Name:            obj.Name,
			Size:            obj.Size,
			Generation:      obj.Generation,
			MetaGeneration:  obj.MetaGeneration,
			Updated:         obj.Updated,
			Finalized:       obj.Finalized,
			ContentEncoding: obj.ContentEncoding,
			CRC32C:          obj.CRC32C,
			Metadata:        obj.Metadata,
		}
		listing.MinObjects = append(listing.MinObjects, minObj)
	}

	logger.Debugf("CustomListBucket: received %d objects, %d collapsed runs", len(listing.MinObjects), len(listing.CollapsedRuns))

	return listing, nil
}

// All other methods delegate to the wrapped bucket

func (b *customListBucket) Name() string {
	return b.wrapped.Name()
}

func (b *customListBucket) BucketType() gcs.BucketType {
	return b.wrapped.BucketType()
}

func (b *customListBucket) NewReaderWithReadHandle(ctx context.Context, req *gcs.ReadObjectRequest) (gcs.StorageReader, error) {
	return b.wrapped.NewReaderWithReadHandle(ctx, req)
}

func (b *customListBucket) NewMultiRangeDownloader(ctx context.Context, req *gcs.MultiRangeDownloaderRequest) (gcs.MultiRangeDownloader, error) {
	return b.wrapped.NewMultiRangeDownloader(ctx, req)
}

func (b *customListBucket) CreateObject(ctx context.Context, req *gcs.CreateObjectRequest) (*gcs.Object, error) {
	return b.wrapped.CreateObject(ctx, req)
}

func (b *customListBucket) CreateObjectChunkWriter(ctx context.Context, req *gcs.CreateObjectRequest, chunkSize int, callBack func(bytesUploadedSoFar int64)) (gcs.Writer, error) {
	return b.wrapped.CreateObjectChunkWriter(ctx, req, chunkSize, callBack)
}

func (b *customListBucket) CreateAppendableObjectWriter(ctx context.Context, req *gcs.CreateObjectChunkWriterRequest) (gcs.Writer, error) {
	return b.wrapped.CreateAppendableObjectWriter(ctx, req)
}

func (b *customListBucket) FinalizeUpload(ctx context.Context, writer gcs.Writer) (*gcs.MinObject, error) {
	return b.wrapped.FinalizeUpload(ctx, writer)
}

func (b *customListBucket) FlushPendingWrites(ctx context.Context, writer gcs.Writer) (*gcs.MinObject, error) {
	return b.wrapped.FlushPendingWrites(ctx, writer)
}

func (b *customListBucket) CopyObject(ctx context.Context, req *gcs.CopyObjectRequest) (*gcs.Object, error) {
	return b.wrapped.CopyObject(ctx, req)
}

func (b *customListBucket) ComposeObjects(ctx context.Context, req *gcs.ComposeObjectsRequest) (*gcs.Object, error) {
	return b.wrapped.ComposeObjects(ctx, req)
}

func (b *customListBucket) StatObject(ctx context.Context, req *gcs.StatObjectRequest) (*gcs.MinObject, *gcs.ExtendedObjectAttributes, error) {
	return b.wrapped.StatObject(ctx, req)
}

func (b *customListBucket) UpdateObject(ctx context.Context, req *gcs.UpdateObjectRequest) (*gcs.Object, error) {
	return b.wrapped.UpdateObject(ctx, req)
}

func (b *customListBucket) DeleteObject(ctx context.Context, req *gcs.DeleteObjectRequest) error {
	return b.wrapped.DeleteObject(ctx, req)
}

func (b *customListBucket) MoveObject(ctx context.Context, req *gcs.MoveObjectRequest) (*gcs.Object, error) {
	return b.wrapped.MoveObject(ctx, req)
}

func (b *customListBucket) DeleteFolder(ctx context.Context, folderName string) error {
	return b.wrapped.DeleteFolder(ctx, folderName)
}

func (b *customListBucket) GetFolder(ctx context.Context, folderName string) (*gcs.Folder, error) {
	return b.wrapped.GetFolder(ctx, folderName)
}

func (b *customListBucket) RenameFolder(ctx context.Context, folderName string, destinationFolderId string) (*gcs.Folder, error) {
	return b.wrapped.RenameFolder(ctx, folderName, destinationFolderId)
}

func (b *customListBucket) CreateFolder(ctx context.Context, folderName string) (*gcs.Folder, error) {
	return b.wrapped.CreateFolder(ctx, folderName)
}

func (b *customListBucket) GCSName(object *gcs.MinObject) string {
	return b.wrapped.GCSName(object)
}
