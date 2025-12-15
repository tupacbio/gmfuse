// Copyright 2020 Google LLC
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

package auth

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/googlecloudplatform/gcsfuse/v3/internal/logger"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	storagev1 "google.golang.org/api/storage/v1"
)

const UniverseDomainDefault = "googleapis.com"

func getUniverseDomain(ctx context.Context, contents []byte, scope string) (string, error) {
	creds, err := google.CredentialsFromJSON(ctx, contents, scope)
	if err != nil {
		err = fmt.Errorf("CredentialsFromJSON(): %w", err)
		return "", err
	}

	domain, err := creds.GetUniverseDomain()
	if err != nil {
		err = fmt.Errorf("GetUniverseDomain(): %w", err)
		return "", err
	}

	return domain, nil
}

// Create token source from the JSON file at the supplide path.
func newTokenSourceFromPath(ctx context.Context, path string, scope string) (oauth2.TokenSource, error) {
	// Read the file.
	contents, err := os.ReadFile(path)
	if err != nil {
		err = fmt.Errorf("ReadFile(%q): %w", path, err)
		return nil, err
	}

	// By default, a standard OAuth 2.0 token source is created
	// Create a config struct based on its contents.
	jwtConfig, err := google.JWTConfigFromJSON(contents, scope)
	if err != nil {
		err = fmt.Errorf("JWTConfigFromJSON: %w", err)
		return nil, err
	}

	domain, err := getUniverseDomain(ctx, contents, scope)
	if err != nil {
		return nil, err
	}

	// By default, a standard OAuth 2.0 token source is created
	ts := jwtConfig.TokenSource(ctx)

	// For non-GDU universe domains, token exchange is impossible and services
	// must support self-signed JWTs with scopes.
	// Override the token source to use self-signed JWT.
	if domain != UniverseDomainDefault {
		// Create self signed JWT access token.
		ts, err = google.JWTAccessTokenSourceWithScope(contents, scope)
		if err != nil {
			err = fmt.Errorf("JWTAccessTokenSourceWithScope: %w", err)
			return nil, err
		}
	}
	return ts, err
}

// Environment variable name for access token fallback.
const CloudSDKAuthAccessTokenEnvVar = "CLOUDSDK_AUTH_ACCESS_TOKEN"

// newStaticTokenSource creates a static token source from a raw access token.
// Logs a warning since the token won't auto-refresh.
func newStaticTokenSource(accessToken string, source string) oauth2.TokenSource {
	logger.Warnf("Using static access token from %s. Token will not auto-refresh and may expire.", source)
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: accessToken})
}

// newTokenSourceFromAccessTokenFile reads a raw access token from a file and
// creates a static token source.
func newTokenSourceFromAccessTokenFile(path string) (oauth2.TokenSource, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading access token file %q: %w", path, err)
	}
	token := strings.TrimSpace(string(contents))
	if token == "" {
		return nil, fmt.Errorf("access token file %q is empty", path)
	}
	return newStaticTokenSource(token, fmt.Sprintf("file %q", path)), nil
}

// GetTokenSource generates the token-source for GCS endpoint by following oauth2.0 authentication
// for key-file, access-token-file, token-url, and default-credential flow.
// It also supports generating the self-signed JWT tokenSource for key-file authentication which can be
// used by custom-endpoint(e.g. TPC).
//
// Priority order:
//  1. keyFile - Service account JSON key file
//  2. accessTokenFile - File containing raw access token
//  3. tokenUrl - URL to fetch token from
//  4. CLOUDSDK_AUTH_ACCESS_TOKEN env var - Raw access token
//  5. ADC - Application Default Credentials
func GetTokenSource(
	ctx context.Context,
	keyFile string,
	accessTokenFile string,
	tokenUrl string,
	reuseTokenFromUrl bool,
) (tokenSrc oauth2.TokenSource, err error) {
	// Create the oauth2 token source.
	const scope = storagev1.DevstorageFullControlScope
	var method string

	if keyFile != "" {
		tokenSrc, err = newTokenSourceFromPath(ctx, keyFile, scope)
		method = "newTokenSourceFromPath"
	} else if accessTokenFile != "" {
		tokenSrc, err = newTokenSourceFromAccessTokenFile(accessTokenFile)
		method = "newTokenSourceFromAccessTokenFile"
	} else if tokenUrl != "" {
		tokenSrc, err = newProxyTokenSource(ctx, tokenUrl, reuseTokenFromUrl)
		method = "newProxyTokenSource"
	} else if envToken := os.Getenv(CloudSDKAuthAccessTokenEnvVar); envToken != "" {
		tokenSrc = newStaticTokenSource(envToken, fmt.Sprintf("environment variable %s", CloudSDKAuthAccessTokenEnvVar))
		method = "StaticTokenSource(env)"
	} else {
		tokenSrc, err = google.DefaultTokenSource(ctx, scope)
		method = "DefaultTokenSource"
	}

	if err != nil {
		err = fmt.Errorf("%s: %w", method, err)
		return
	}
	return
}
