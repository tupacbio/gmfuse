# Access Token Authentication Support

## Overview

This document describes the implementation of raw access token authentication support for gcsfuse. This allows users to authenticate using a pre-obtained access token (e.g., from `gcloud auth print-access-token` or a downscoped token) instead of service account key files or ADC.

## Usage

### Option 1: Access Token File (Recommended)

Store your access token in a file and pass the path:

```bash
# Get a token and save it to a file
gcloud auth print-access-token > /tmp/token.txt

# Mount using the token file
gcsfuse --access-token-file=/tmp/token.txt my-bucket /mnt/bucket
```

This is the recommended approach because:
- The token doesn't appear in process listings (`ps aux`)
- More secure than passing tokens via command line or environment variables

### Option 2: Environment Variable

Set the `CLOUDSDK_AUTH_ACCESS_TOKEN` environment variable:

```bash
export CLOUDSDK_AUTH_ACCESS_TOKEN=$(gcloud auth print-access-token)
gcsfuse my-bucket /mnt/bucket
```

The environment variable is only used if no explicit auth method is specified (no `--key-file`, `--access-token-file`, or `--token-url`).

## Authentication Priority Order

1. `--key-file` - Service account JSON key file
2. `--access-token-file` - File containing raw access token
3. `--token-url` - URL endpoint that returns OAuth2 tokens
4. `CLOUDSDK_AUTH_ACCESS_TOKEN` environment variable
5. Application Default Credentials (ADC)

## Mutual Exclusivity

The following flags are mutually exclusive and cannot be used together:
- `--key-file`
- `--access-token-file`
- `--token-url`

Using more than one will result in an error at startup.

## Important Notes

### Token Expiration

Static access tokens (from file or environment variable) **will not auto-refresh**. When using this authentication method:

- A warning is logged at startup indicating the token won't refresh
- Google Cloud access tokens typically expire after 1 hour
- You'll need to remount or refresh the token manually before expiration

### Token File Format

The token file should contain only the raw access token string, with optional whitespace:

```
ya29.c.c0ASRK0GYB...your-token-here...
```

No JSON wrapping or additional formatting is required.

## Configuration

### CLI Flag

```
--access-token-file string   Path to a file containing a raw access token for Bearer 
                             authentication (e.g., from 'gcloud auth print-access-token'). 
                             The file should contain only the token string. Mutually 
                             exclusive with --key-file and --token-url. If not set, the 
                             CLOUDSDK_AUTH_ACCESS_TOKEN environment variable is checked 
                             as a fallback.
```

### Config File

```yaml
gcs-auth:
  access-token-file: /path/to/token.txt
```

## Implementation Details

### Files Modified

| File | Changes |
|------|---------|
| `cfg/params.yaml` | Added `access-token-file` parameter |
| `cfg/config.go` | Auto-generated with new field |
| `cfg/validate.go` | Added mutual exclusivity validation |
| `cfg/validate_test.go` | Added tests for auth config validation |
| `internal/auth/auth.go` | Added `newStaticTokenSource()` and `newTokenSourceFromAccessTokenFile()`, updated `GetTokenSource()` |
| `internal/storage/storageutil/client.go` | Added `AccessTokenFile` field to `StorageClientConfig` |
| `internal/storage/storageutil/auth_client_option.go` | Added handling for `AccessTokenFile` in `GetClientAuthOptionsAndToken()` |
| `cmd/legacy_main.go` | Pass `AccessTokenFile` to storage config |

### Key Functions

- `auth.GetTokenSource()` - Now accepts `accessTokenFile` parameter and checks `CLOUDSDK_AUTH_ACCESS_TOKEN` env var
- `auth.newStaticTokenSource()` - Creates a static token source with warning about no refresh
- `auth.newTokenSourceFromAccessTokenFile()` - Reads token from file and creates static token source
- `cfg.isValidGcsAuthConfig()` - Validates mutual exclusivity of auth methods
