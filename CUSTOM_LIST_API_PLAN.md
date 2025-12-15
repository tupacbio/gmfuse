# Custom List API Integration Plan

## Problem Statement

GCS tokens allow scoping read/write/delete operations to specific object paths, but **listing operations cannot be scoped to a prefix** at the token level. This means a token that grants access to `bucket/user123/` will still allow listing ALL objects in the bucket.

**Goal**: Replace GCS list API calls with a custom API that enforces path-based access control for listing operations.

---

## IMPLEMENTATION STATUS: COMPLETE

The custom list API integration has been fully implemented in both gcsfuse and the gminer backend.

### Building with Custom List API (gcsfuse)

```bash
# Build with the gminer FUSE API URL
go build -ldflags "-X github.com/googlecloudplatform/gcsfuse/v3/internal/storage.CustomListAPIURL=https://your-gminer-domain.com/api/fuse/list" .
```

### Running with Custom List API

```bash
# Set the API key environment variable (use your PersonalAccessToken from gminer)
export GMINER_FUSE_API_KEY="your-personal-access-token"

# Mount the bucket (the custom list API will be used automatically)
./gcsfuse gminer-bucket /mnt/bucket
```

### Files Created/Modified

**gcsfuse (~/repos/gmfuse):**
1. **NEW**: `internal/storage/custom_list_bucket.go` - Custom bucket wrapper
2. **MODIFIED**: `internal/gcsx/bucket_manager.go` - Wires up the custom bucket

**gminer (~/repos/gminer):**
1. **NEW**: `lib/gminer_web/controllers/fuse_controller.ex` - FUSE list API endpoint
2. **MODIFIED**: `lib/gminer_web/router.ex` - Added `/api/fuse/list` route

---

## GMiner Backend Implementation

The gminer backend provides the `/api/fuse/list` endpoint that handles authorization and proxies to GCS.

### Authentication

Uses the existing `PersonalAccessToken` system (same as CLI auth). Users authenticate with their CLI token:

```
Authorization: Bearer <personal-access-token>
```

### Authorization Flow

1. The endpoint extracts the `prefix` from the request body
2. The prefix must be in workspace format: `workspaces/{owner_uuid}/{workspace_uuid}/...`
3. Uses `WorkspaceAuthorize.check_workspace_authorization_for_path/2` to verify user access
4. If authorized, proxies the request to GCS
5. Transforms GCS response to the expected format

### Endpoint Details

```
POST /api/fuse/list
Content-Type: application/json
Authorization: Bearer <personal-access-token>
```

### Access Rules

| Prefix Format | Result |
|--------------|--------|
| Empty prefix | Returns empty results (no bucket-level listing) |
| `workspaces/{owner}/{ws}/...` | Checks if user has access to workspace |
| Any other format | Returns 400 Bad Request |

---

## GCS API Reference (for understanding the proxy implementation)

### GCS API to Proxy

The gminer server proxies requests to the **GCS JSON API Objects.list** endpoint:

```
GET https://storage.googleapis.com/storage/v1/b/{bucket}/o
```

Documentation: https://cloud.google.com/storage/docs/json_api/v1/objects/list

### Request Your Server Receives

gcsfuse will POST to your API URL with:

**Headers:**
```
Content-Type: application/json
Authorization: Bearer <GMINER_FUSE_API_KEY>
```

**Body:**
```json
{
    "bucket": "my-bucket",
    "prefix": "user123/documents/",
    "delimiter": "/",
    "includeTrailingDelimiter": true,
    "includeFoldersAsPrefixes": false,
    "continuationToken": "",
    "maxResults": 5000,
    "projection": "noAcl"
}
```

### What Your Server Should Do

1. **Validate Access**: Check if the Bearer token (GMINER_FUSE_API_KEY) grants access to the requested `prefix`

2. **Proxy to GCS**: If authorized, call the GCS API:
   ```
   GET https://storage.googleapis.com/storage/v1/b/{bucket}/o?prefix={prefix}&delimiter={delimiter}&maxResults={maxResults}&pageToken={continuationToken}&projection={projection}&includeTrailingDelimiter={includeTrailingDelimiter}&includeFoldersAsPrefixes={includeFoldersAsPrefixes}
   ```

3. **Return Response**: Transform and return the GCS response

### GCS API Parameters Mapping

| gcsfuse Request Field | GCS API Query Parameter |
|-----------------------|-------------------------|
| `bucket` | Path parameter: `/b/{bucket}/o` |
| `prefix` | `?prefix=` |
| `delimiter` | `?delimiter=` |
| `includeTrailingDelimiter` | `?includeTrailingDelimiter=` |
| `includeFoldersAsPrefixes` | `?includeFoldersAsPrefixes=` |
| `continuationToken` | `?pageToken=` |
| `maxResults` | `?maxResults=` |
| `projection` | `?projection=` (values: "full" or "noAcl") |

### GCS API Response Format

GCS returns:
```json
{
    "kind": "storage#objects",
    "nextPageToken": "...",
    "prefixes": ["user123/documents/subfolder/"],
    "items": [
        {
            "name": "user123/documents/file1.txt",
            "size": "1024",
            "generation": "1234567890",
            "metageneration": "1",
            "updated": "2024-01-15T10:30:00.000Z",
            "contentEncoding": "",
            "crc32c": "AAAAAA==",
            "metadata": {}
        }
    ]
}
```

### Response Your Server Should Return

Transform the GCS response to:
```json
{
    "objects": [
        {
            "name": "user123/documents/file1.txt",
            "size": 1024,
            "generation": 1234567890,
            "metageneration": 1,
            "updated": "2024-01-15T10:30:00Z",
            "finalized": "2024-01-15T10:30:00Z",
            "contentEncoding": "",
            "crc32c": 12345678,
            "metadata": {}
        }
    ],
    "collapsedRuns": [
        "user123/documents/subfolder/"
    ],
    "continuationToken": "next-page-token-or-empty-string"
}
```

### Field Mapping: GCS to Your Response

| GCS Field | Your Response Field | Notes |
|-----------|---------------------|-------|
| `items[].name` | `objects[].name` | String |
| `items[].size` | `objects[].size` | Parse string to uint64 |
| `items[].generation` | `objects[].generation` | Parse string to int64 |
| `items[].metageneration` | `objects[].metageneration` | Parse string to int64 |
| `items[].updated` | `objects[].updated` | RFC3339 timestamp |
| `items[].timeFinalized` | `objects[].finalized` | RFC3339 timestamp (optional) |
| `items[].contentEncoding` | `objects[].contentEncoding` | String (optional) |
| `items[].crc32c` | `objects[].crc32c` | Base64 decode to uint32 (optional) |
| `items[].metadata` | `objects[].metadata` | Map of strings (optional) |
| `prefixes[]` | `collapsedRuns[]` | Array of strings |
| `nextPageToken` | `continuationToken` | String (empty if no more pages) |

### CRC32C Decoding

GCS returns CRC32C as base64-encoded. To convert:
```go
import "encoding/base64"

func decodeCRC32C(b64 string) (*uint32, error) {
    decoded, err := base64.StdEncoding.DecodeString(b64)
    if err != nil {
        return nil, err
    }
    if len(decoded) != 4 {
        return nil, fmt.Errorf("invalid crc32c length")
    }
    val := binary.BigEndian.Uint32(decoded)
    return &val, nil
}
```

### Error Responses

| Scenario | HTTP Status | Response |
|----------|-------------|----------|
| Invalid/missing token | 401 | `{"error": "unauthorized"}` |
| Access denied to prefix | 403 | `{"error": "access denied to prefix: user123/"}` |
| Bucket not found | 404 | `{"error": "bucket not found"}` |
| GCS error | 502 | `{"error": "upstream error: ..."}` |
| Server error | 500 | `{"error": "internal server error"}` |

---

## Actual Implementation: GMiner Elixir Backend

The gminer backend is implemented in Elixir/Phoenix. See `lib/gminer_web/controllers/fuse_controller.ex`:

```elixir
defmodule GMinerWeb.FuseController do
  use GMinerWeb, :controller
  
  alias GMinerWeb.Plugs.WorkspaceAuthorize
  
  def list(conn, params) do
    user = conn.assigns.current_user
    prefix = Map.get(params, "prefix", "")
    
    case authorize_prefix(user, prefix) do
      :ok ->
        # User has access, proxy to GCS
        proxy_list_to_gcs(conn, prefix, ...)
        
      {:error, :empty_prefix} ->
        # No bucket-level listing allowed
        json(conn, %{objects: [], collapsedRuns: [], continuationToken: ""})
        
      {:error, :unauthorized} ->
        conn |> put_status(:forbidden) |> json(%{error: "Access denied"})
    end
  end
  
  defp authorize_prefix(user, prefix) do
    # Uses existing workspace authorization
    case WorkspaceAuthorize.check_workspace_authorization_for_path(user, prefix) do
      {:ok, _} -> :ok
      {:error, _} -> {:error, :unauthorized}
    end
  end
end
```

### Key Features

1. **Reuses existing auth**: Uses `PersonalAccessToken` and `ApiAuthPlug` (same as CLI)
2. **Workspace authorization**: Uses existing `check_workspace_authorization_for_path/2`
3. **No new tables needed**: No migrations or new token types required
4. **GCS proxy**: Uses `GCloudAPI.list_gcloud_path/2` to proxy requests

---

## Example Alternative Implementation (Node.js/Express)

For reference, here's how you might implement this in Node.js:

```javascript
const express = require('express');
const { Storage } = require('@google-cloud/storage');

const app = express();
app.use(express.json());

const storage = new Storage();

// Your access control logic
function checkAccess(apiKey, bucket, prefix) {
    // Implement your access control logic here
    // Return true if the apiKey grants access to bucket/prefix
    return true;
}

app.post('/api/v1/gcs/list', async (req, res) => {
    const authHeader = req.headers.authorization;
    if (!authHeader || !authHeader.startsWith('Bearer ')) {
        return res.status(401).json({ error: 'unauthorized' });
    }
    const apiKey = authHeader.substring(7);
    
    const { bucket, prefix, delimiter, includeTrailingDelimiter, 
            includeFoldersAsPrefixes, continuationToken, maxResults, projection } = req.body;
    
    // Check access
    if (!checkAccess(apiKey, bucket, prefix)) {
        return res.status(403).json({ error: `access denied to prefix: ${prefix}` });
    }
    
    try {
        const [files, nextQuery, apiResponse] = await storage.bucket(bucket).getFiles({
            prefix,
            delimiter,
            maxResults: maxResults || 1000,
            pageToken: continuationToken || undefined,
            autoPaginate: false,
        });
        
        const objects = files.map(file => ({
            name: file.name,
            size: parseInt(file.metadata.size, 10),
            generation: parseInt(file.metadata.generation, 10),
            metageneration: parseInt(file.metadata.metageneration, 10),
            updated: file.metadata.updated,
            finalized: file.metadata.timeFinalized,
            contentEncoding: file.metadata.contentEncoding || '',
            crc32c: decodeCRC32C(file.metadata.crc32c),
            metadata: file.metadata.metadata || {},
        }));
        
        res.json({
            objects,
            collapsedRuns: apiResponse.prefixes || [],
            continuationToken: nextQuery?.pageToken || '',
        });
    } catch (err) {
        console.error('GCS error:', err);
        res.status(502).json({ error: `upstream error: ${err.message}` });
    }
});

function decodeCRC32C(b64) {
    if (!b64) return null;
    const buf = Buffer.from(b64, 'base64');
    return buf.readUInt32BE(0);
}

app.listen(3000, () => console.log('Server running on port 3000'));
```

---

## Architecture Overview

### Current Flow: FUSE to GCS

```
User: ls /mnt/bucket/dir/
        |
        v
[FUSE Kernel] --> OpenDir, ReadDir
        |
        v
[internal/fs/fs.go] OpenDir/ReadDir
        |
        v
[internal/fs/handle/dir_handle.go] ReadDir() / FetchEntryCores()
        |
        v
[internal/fs/inode/dir.go] readObjects()
        |
        v
[gcs.Bucket interface] ListObjects()
        |
        v
[Bucket wrapper stack] (caching, monitoring, rate limiting, prefix)
        |
        v
[internal/storage/bucket_handle.go] ListObjects() <-- GCS API CALL
        |
        v
[cloud.google.com/go/storage] Objects.list API
```

### New Flow with Custom List API

```
User: ls /mnt/bucket/dir/
        |
        v
[FUSE Kernel] --> OpenDir, ReadDir
        |
        v
[internal/fs/fs.go] OpenDir/ReadDir
        |
        v
[internal/fs/handle/dir_handle.go] ReadDir() / FetchEntryCores()
        |
        v
[internal/fs/inode/dir.go] readObjects()
        |
        v
[gcs.Bucket interface] ListObjects()
        |
        v
[customListBucket] ListObjects() <-- INTERCEPTS HERE
        |
        v
[Your Custom API] POST /api/v1/gcs/list
        |
        v
[Custom API validates path access]
        |
        v
[Custom API proxies to GCS Objects.list]
        |
        v
[Returns filtered/authorized listing]
```

---

## Implementation Checklist

### gcsfuse (Go)
- [x] Create `internal/storage/custom_list_bucket.go`
- [x] Implement all `gcs.Bucket` interface methods (pass-through for non-list)
- [x] Implement custom HTTP client for list API calls
- [x] Wire up in bucket_manager.go
- [x] Add build flag for API URL
- [x] Add environment variable for API key

### gminer Backend (Elixir)
- [x] Create `lib/gminer_web/controllers/fuse_controller.ex`
- [x] Add route in `lib/gminer_web/router.ex`
- [x] Implement workspace authorization check
- [x] Implement GCS proxy
- [x] Transform GCS response to expected format

### Testing (optional)
- [ ] Write unit tests for gcsfuse
- [ ] Write unit tests for gminer controller
- [ ] Write integration tests

---

## Security Considerations

1. **Token handling**: The GMINER_FUSE_API_KEY is sent as Bearer token - keep it secure
2. **HTTPS**: Always use HTTPS for your custom API
3. **Validation**: Your API must validate all requests against the token
4. **Audit logging**: Log all list requests for security auditing
5. **Rate limiting**: Consider rate limiting on your API

---

## Comparison: List vs Read/Write/Delete

| Operation | GCS API | Can Scope with Token? | Custom API Needed? |
|-----------|---------|----------------------|-------------------|
| **List** | Objects.list | NO - lists entire bucket | YES |
| **Read** | Objects.get | YES - via IAM conditions | NO |
| **Write** | Objects.insert | YES - via IAM conditions | NO |
| **Delete** | Objects.delete | YES - via IAM conditions | NO |
| **Stat** | Objects.get (metadata) | YES - via IAM conditions | NO |

---

## Troubleshooting

### Custom list API not being used

1. Check that `CustomListAPIURL` was set at build time:
   ```bash
   strings ./gcsfuse | grep "your-api.com"
   ```

2. Check that `GMINER_FUSE_API_KEY` is set:
   ```bash
   echo $GMINER_FUSE_API_KEY
   ```

3. Check the logs for "Enabling custom list API" message

### API key not being sent

The API key is sent in the `Authorization` header as a Bearer token:
```
Authorization: Bearer <your-api-key>
```

### Debugging requests

Set log severity to TRACE to see detailed request logs:
```bash
gcsfuse --log-severity=trace my-bucket /mnt/bucket
```
