package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	compute "cloud.google.com/go/compute/apiv1"
	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google/externalaccount"
	"google.golang.org/api/iterator"
	oauth2api "google.golang.org/api/oauth2/v2"
	"google.golang.org/api/option"
	"gopkg.in/yaml.v3"
)

// --- Configuration Structure ---
type Config struct {
	GCP struct {
		ProjectID string `yaml:"project_id"`
		Zone      string `yaml:"zone"`
	} `yaml:"gcp"`
	WorkloadIdentity struct {
		PoolID             string `yaml:"pool_id"`
		ProviderID         string `yaml:"provider_id"`
		ImpersonateSAEmail string `yaml:"impersonate_sa_email"`
	} `yaml:"workload_identity"`
	OIDC struct {
		IssuerURI      string `yaml:"issuer_uri"`
		Audience       string `yaml:"audience"`
		Subject        string `yaml:"subject"`
		PrivateKeyPath string `yaml:"private_key_path"`
	} `yaml:"oidc"`
}

// The required scopes for Compute Engine API access and identity info
const (
	SCOPE_COMPUTE = "https://www.googleapis.com/auth/compute.readonly"
	SCOPE_EMAIL   = "https://www.googleapis.com/auth/userinfo.email"
)

// loadConfig reads and parses config.yaml
func loadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	return &config, nil
}

// --- Step 1: JWT Generation ---

func generateSignedJWT(config *Config) (string, error) {
	signBytes, err := os.ReadFile(config.OIDC.PrivateKeyPath)
	if err != nil {
		return "", fmt.Errorf("could not read private key file: %w", err)
	}

	signingKey, err := jwt.ParseRSAPrivateKeyFromPEM(signBytes)
	if err != nil {
		return "", fmt.Errorf("failed to parse private key: %w", err)
	}

	now := time.Now()
	claims := jwt.MapClaims{
		"iss": config.OIDC.IssuerURI,
		"aud": config.OIDC.Audience,
		"sub": config.OIDC.Subject,
		"exp": jwt.NewNumericDate(now.Add(5 * time.Minute)),
		"iat": jwt.NewNumericDate(now),
		"jti": fmt.Sprintf("jwt-id-%d", now.Unix()),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	// Set the kid header to match the JWKS
	token.Header["kid"] = "key-1"
	return token.SignedString(signingKey)
}

// CustomTokenSupplier implements SubjectTokenSupplier interface
type CustomTokenSupplier struct {
	config *Config
}

func (s *CustomTokenSupplier) SubjectToken(ctx context.Context, options externalaccount.SupplierOptions) (string, error) {
	return generateSignedJWT(s.config)
}

// showTokenIdentity displays the authenticated identity from tokeninfo API
func showTokenIdentity(token *oauth2.Token) error {
	ctx := context.Background()

	// Call tokeninfo API
	oauth2Service, err := oauth2api.NewService(ctx)
	if err != nil {
		return fmt.Errorf("failed to create oauth2 service: %w", err)
	}

	tokenInfo, err := oauth2Service.Tokeninfo().AccessToken(token.AccessToken).Do()
	if err != nil {
		return fmt.Errorf("failed to get tokeninfo: %w", err)
	}

	fmt.Printf("🔐 Authenticated as (from tokeninfo API): %s\n", tokenInfo.Email)

	return nil
}

// --- Step 2 & 3: Token Exchange and API Call ---

func main() {
	ctx := context.Background()

	// Load configuration
	config, err := loadConfig("config.yaml")
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}

	fmt.Println("✅ 1. Configuration loaded successfully.")

	// 2. Configure the Workload Identity Federation TokenSource with impersonation
	stsConfig := externalaccount.Config{
		Audience:                       fmt.Sprintf("//iam.googleapis.com/%s/providers/%s", config.WorkloadIdentity.PoolID, config.WorkloadIdentity.ProviderID),
		SubjectTokenType:               "urn:ietf:params:oauth:token-type:jwt",
		TokenURL:                       "https://sts.googleapis.com/v1/token",
		ServiceAccountImpersonationURL: fmt.Sprintf("https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:generateAccessToken", config.WorkloadIdentity.ImpersonateSAEmail),
		Scopes:                         []string{SCOPE_COMPUTE, SCOPE_EMAIL},
		SubjectTokenSupplier:           &CustomTokenSupplier{config: config},
	}

	tokenSource, err := externalaccount.NewTokenSource(ctx, stsConfig)
	if err != nil {
		log.Fatalf("❌ 2. Failed to create token source: %v", err)
	}

	gcpToken, err := tokenSource.Token()
	if err != nil {
		log.Fatalf("❌ 2. Failed to exchange JWT for GCP Access Token (STS error): %v", err)
	}
	fmt.Printf("✅ 2. GCP Access Token Obtained (Expires: %v)\n", gcpToken.Expiry.Format(time.RFC3339))

	// Show the authenticated identity
	err = showTokenIdentity(gcpToken)
	if err != nil {
		log.Fatalf("❌ Failed to get token info: %v", err)
	}

	// 3. List VMs using the GCP Token
	err = listComputeInstances(ctx, config, gcpToken)
	if err != nil {
		log.Fatalf("❌ 3. Failed to list Compute Instances: %v", err)
	}
}

func listComputeInstances(ctx context.Context, config *Config, token *oauth2.Token) error {
	// Create an HTTP client that uses the acquired Access Token
	oauthClient := oauth2.NewClient(ctx, oauth2.StaticTokenSource(token))

	// Create the Compute Engine service client using the authenticated client
	computeService, err := compute.NewInstancesRESTClient(ctx, option.WithHTTPClient(oauthClient))
	if err != nil {
		return fmt.Errorf("failed to create compute client: %w", err)
	}

	fmt.Printf("🔍 3. Listing instances in project **%s**, zone **%s**...\n", config.GCP.ProjectID, config.GCP.Zone)

	// Call the Instances List API method
	req := &computepb.ListInstancesRequest{
		Project: config.GCP.ProjectID,
		Zone:    config.GCP.Zone,
	}
	it := computeService.List(ctx, req)

	count := 0
	for {
		instance, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return fmt.Errorf("error iterating instances: %w", err)
		}

		fmt.Printf("    * Name: %s, Status: %s, MachineType: %s\n",
			*instance.Name,
			*instance.Status,
			*instance.MachineType)
		count++
	}

	fmt.Printf("✅ Found %d Compute Engine instances.\n", count)
	return nil
}
