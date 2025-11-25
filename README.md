# Workload Identity Federation Demo

This demo shows how to authenticate to GCP using OIDC tokens from an external identity provider, without needing service account keys.

## Architecture

```
┌─────────────────┐
│  External IdP   │  (Simulated by our Go app)
│  - Issues JWT   │
│  - Signs with   │
│    private key  │
└────────┬────────┘
         │ 1. Generate signed OIDC JWT
         │
         ▼
┌─────────────────────────────────────────────────┐
│             Google STS (Security Token Service) │
│  - Validates JWT signature using JWKS           │
│  - Checks issuer, audience, expiry              │
│  - Returns federated access token               │
└────────┬────────────────────────────────────────┘
         │ 2. Exchange JWT for federated token
         │
         ▼
┌─────────────────────────────────────────────────┐
│          IAM Service Account Impersonation      │
│  - Federated identity impersonates SA           │
│  - Returns short-lived SA access token          │
└────────┬────────────────────────────────────────┘
         │ 3. Use SA token to access GCP APIs
         │
         ▼
┌─────────────────┐
│   GCP APIs      │
│  (Compute, etc) │
└─────────────────┘
```

## Components

### Terraform Resources

1. **Workload Identity Pool** - Container for federated identities
2. **OIDC Provider** - Validates OIDC tokens from external IdP
   - `issuer_uri`: Identity provider URL (can be fake since we embed JWKS)
   - `jwks_json`: Public keys for JWT verification (embedded, not fetched)
   - `allowed_audiences`: Expected audience in JWT
3. **Service Account** - GCP identity for API access
4. **IAM Bindings**:
   - `roles/iam.workloadIdentityUser`: Allows federated identity → SA impersonation
   - `roles/compute.viewer`: Allows SA → Compute API access

### Generated Files

- `private_key.pem`: RSA private key for signing JWTs
- `public_key.pem`: Public key (converted to JWKS)
- `config.yaml`: Configuration for Go application

## Authentication Flow

### 1. JWT Generation
```go
// App creates OIDC-compliant JWT with claims:
{
  "iss": "https://my.identityprovider.com/issuer",  // Issuer
  "aud": "gcp-client-id",                           // Audience
  "sub": "service-account-identity-from-idp",       // Subject
  "exp": 1234567890,                                // Expiry
  "iat": 1234567890,                                // Issued at
  "jti": "unique-id"                                // JWT ID
}
// Signed with private key, kid="key-1" in header
```

### 2. Token Exchange (STS)
```
POST https://sts.googleapis.com/v1/token
Body: {
  "grantType": "urn:ietf:params:oauth:grant-type:token-exchange",
  "audience": "//iam.googleapis.com/.../workloadIdentityPools/POOL/providers/PROVIDER",
  "subjectToken": "<signed-jwt>",
  "subjectTokenType": "urn:ietf:params:oauth:token-type:jwt"
}

Response: {
  "access_token": "<federated-token>",
  "token_type": "Bearer",
  "expires_in": 3600
}
```

**STS Validation**:
- Verifies JWT signature using public key from `jwks_json`
- Checks `iss` matches provider's `issuer_uri`
- Checks `aud` is in `allowed_audiences`
- Verifies token hasn't expired

### 3. Service Account Impersonation
```
POST https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/SA_EMAIL:generateAccessToken
Authorization: Bearer <federated-token>
Body: {
  "scope": ["https://www.googleapis.com/auth/compute.readonly"]
}

Response: {
  "accessToken": "<sa-access-token>",
  "expireTime": "2025-11-25T12:24:27Z"
}
```

**Authorization Check**:
- Verifies federated identity has `roles/iam.workloadIdentityUser` on SA
- Binding matches: `principalSet://iam.googleapis.com/.../attribute.iss/ISSUER_URI`

### 4. API Access
```
GET https://compute.googleapis.com/compute/v1/projects/PROJECT/zones/ZONE/instances
Authorization: Bearer <sa-access-token>
```

**Authorization Check**:
- Verifies SA has `roles/compute.viewer` on project

## How Impersonation Works

```
Federated Identity → Service Account → GCP APIs
  (needs workloadIdentityUser)  (has resource permissions)
```

**IAM Binding for Impersonation**:
```hcl
# Allow federated identities from this issuer to impersonate SA
member = "principalSet://iam.googleapis.com/projects/PROJECT_NUM/locations/global/workloadIdentityPools/POOL/attribute.iss/ISSUER_URI"
role   = "roles/iam.workloadIdentityUser"
```

**Why Impersonate?**
- Service accounts integrate with all GCP services
- Centralized permission management
- Easier to audit (SA shows in logs)
- Compatible with legacy systems

## Go Application

### Flow
```go
// 1. Load config from config.yaml
config := loadConfig("config.yaml")

// 2. Generate signed JWT
jwt := generateSignedJWT(config)
  → Reads private_key.pem
  → Creates JWT with standard OIDC claims
  → Sets kid="key-1" header
  → Signs with RSA-256

// 3. Create token source (handles STS exchange + impersonation)
tokenSource := externalaccount.NewTokenSource(ctx, {
  Audience: "//iam.googleapis.com/.../providers/PROVIDER",
  SubjectTokenType: "urn:ietf:params:oauth:token-type:jwt",
  SubjectTokenSupplier: CustomTokenSupplier,  // Provides JWT
  ServiceAccountImpersonationURL: "https://iamcredentials.../SA:generateAccessToken",
  Scopes: ["compute.readonly"]
})

// 4. Get access token (auto-handles exchange + impersonation)
token := tokenSource.Token()

// 5. Use token with GCP SDK
client := compute.NewClient(ctx, option.WithTokenSource(tokenSource))
instances := client.List(ctx, project, zone)
```

The Go SDK's `externalaccount` package automatically:
- Calls STS to exchange JWT for federated token
- Calls IAM Credentials API to impersonate SA
- Returns the final SA access token

## Usage

### Setup
```bash
terraform init
terraform apply -auto-approve
```

### Run
```bash
go build -o wif-demo main.go
./wif-demo
```

### Cleanup
```bash
terraform destroy -auto-approve
```

## Key Innovation: Embedded JWKS

**No Public OIDC Endpoint Required!**

Traditional setup requires Google to fetch JWKS from issuer:
```
Google STS fetches:
  GET https://issuer/.well-known/openid-configuration
  GET https://issuer/jwks.json
```

This demo embeds JWKS directly in the provider:
```hcl
oidc {
  issuer_uri = "https://my.identityprovider.com/issuer"  # Can be fake
  jwks_json  = "{...}"  # Public key embedded directly
}
```

Google uses the embedded `jwks_json` instead of fetching from `issuer_uri`. This eliminates the need for a publicly accessible OIDC discovery endpoint.

## Files

- `main.tf` - Terraform infrastructure (includes inline JWKS generation)
- `variables.tf` - Configurable values (project ID, region, etc.)
- `outputs.tf` - Minimal outputs for reference
- `main.go` - Demo application
- `go.mod` / `go.sum` - Go dependencies
- `config.yaml` - Generated runtime config (auto-created by Terraform, gitignored)
- `private_key.pem` - Generated RSA private key (gitignored)
- `public_key.pem` - Generated RSA public key (gitignored)
