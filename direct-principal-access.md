# Direct Principal Access Migration Plan

This document outlines the changes needed to convert from **Service Account Impersonation** to **Direct Principal Access**.

## Overview

### Current Architecture (Service Account Impersonation)
```
External JWT → STS Token → SA Impersonation Token → GCP API
              (Step 1)     (Step 2)                  (Step 3)
```

### New Architecture (Direct Principal Access)
```
External JWT → STS Token → GCP API
              (Step 1)     (Step 2)
```

**Benefits:**
- ✅ Simpler: 1 fewer API call, 1 fewer IAM binding
- ✅ Faster: No impersonation step (~100ms latency reduction)
- ✅ Better audit: Logs show actual federated identity, not shared SA
- ✅ Less attack surface: No intermediate service account to secure

---

## Terraform Changes

### Resources to Remove

#### 1. Service Account
```hcl
# REMOVE: main.tf lines ~96-102
resource "google_service_account" "wif_sa" {
  account_id   = var.service_account_id
  display_name = "WIF Demo Service Account"
  description  = "Service account for Workload Identity Federation demonstration"
  project      = var.project_id
}
```

#### 2. Service Account IAM Binding
```hcl
# REMOVE: main.tf lines ~104-109
resource "google_project_iam_member" "sa_compute_viewer" {
  project = var.project_id
  role    = "roles/compute.viewer"
  member  = "serviceAccount:${google_service_account.wif_sa.email}"
}
```

#### 3. Workload Identity User Binding
```hcl
# REMOVE: main.tf lines ~111-116
resource "google_service_account_iam_member" "workload_identity_user" {
  service_account_id = google_service_account.wif_sa.name
  role               = "roles/iam.workloadIdentityUser"
  member             = "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.pool.name}/attribute.iss/${local.issuer_uri}"
}
```

#### 4. Service Account Variable
```hcl
# REMOVE: variables.tf lines ~49-53
variable "service_account_id" {
  description = "Service Account ID for impersonation"
  type        = string
  default     = "wif-demo-sa"
}
```

#### 5. Service Account Output
```hcl
# REMOVE: outputs.tf lines ~1-4
output "service_account_email" {
  description = "Service Account email for impersonation"
  value       = google_service_account.wif_sa.email
}
```

### Resources to Add

#### Direct Federated Principal IAM Binding

We'll use **Specific Principal** binding for a single identity:

```hcl
# ADD: main.tf (after OIDC provider resource)
# Grant Compute Engine Viewer role directly to the specific federated principal
resource "google_project_iam_member" "federated_compute_viewer" {
  project = var.project_id
  role    = "roles/compute.viewer"
  # Specific principal - grants to the exact subject from JWT
  member  = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.pool.name}/subject/${var.oidc_subject}"
}
```

### Variables to Add

```hcl
# ADD: variables.tf (replace service_account_id)
variable "oidc_subject" {
  description = "OIDC subject claim (sub) from JWT for principal binding"
  type        = string
  default     = "service-account-identity-from-idp"
}
```

### Resources to Update

#### Config YAML Generation
```hcl
# UPDATE: main.tf lines ~118-140
resource "local_file" "config_yaml" {
  content = yamlencode({
    gcp = {
      project_id = var.project_id
      zone       = var.zone
    }
    workload_identity = {
      pool_id     = google_iam_workload_identity_pool.pool.name
      provider_id = var.provider_id
      # REMOVED: impersonate_sa_email
      # ADDED: principal identifier for reference
      principal   = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.pool.name}/subject/${var.oidc_subject}"
    }
    oidc = {
      issuer_uri       = local.issuer_uri
      audience         = var.allowed_audiences[0]
      subject          = var.oidc_subject
      private_key_path = "private_key.pem"
    }
  })
  filename        = "${path.module}/config.yaml"
  file_permission = "0644"
}
```

---

## Go Code Changes (main.go)

### 1. Update Config Struct
```go
// CHANGE: Lines ~26-30
// FROM:
WorkloadIdentity struct {
    PoolID             string `yaml:"pool_id"`
    ProviderID         string `yaml:"provider_id"`
    ImpersonateSAEmail string `yaml:"impersonate_sa_email"`
} `yaml:"workload_identity"`

// TO:
WorkloadIdentity struct {
    PoolID     string `yaml:"pool_id"`
    ProviderID string `yaml:"provider_id"`
    Principal  string `yaml:"principal"` // Optional: for reference/logging
} `yaml:"workload_identity"`
```

### 2. Update STS Configuration
```go
// CHANGE: Lines ~110-117
// FROM:
stsConfig := externalaccount.Config{
    Audience:                       fmt.Sprintf("//iam.googleapis.com/%s/providers/%s", config.WorkloadIdentity.PoolID, config.WorkloadIdentity.ProviderID),
    SubjectTokenType:               "urn:ietf:params:oauth:token-type:jwt",
    TokenURL:                       "https://sts.googleapis.com/v1/token",
    ServiceAccountImpersonationURL: fmt.Sprintf("https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:generateAccessToken", config.WorkloadIdentity.ImpersonateSAEmail),
    Scopes:                         []string{SCOPE},
    SubjectTokenSupplier:           &CustomTokenSupplier{config: config},
}

// TO:
stsConfig := externalaccount.Config{
    Audience:             fmt.Sprintf("//iam.googleapis.com/%s/providers/%s", config.WorkloadIdentity.PoolID, config.WorkloadIdentity.ProviderID),
    SubjectTokenType:     "urn:ietf:params:oauth:token-type:jwt",
    TokenURL:             "https://sts.googleapis.com/v1/token",
    // REMOVED: ServiceAccountImpersonationURL
    Scopes:               []string{SCOPE},
    SubjectTokenSupplier: &CustomTokenSupplier{config: config},
}
```

**Total Code Changes:** 2 required (struct + config)

---

## Principal Identifier Format

### Specific Principal (Single Identity)
```
principal://iam.googleapis.com/POOL_NAME/subject/SUBJECT_VALUE
```

**Example:**
```
principal://iam.googleapis.com/projects/925104043997/locations/global/workloadIdentityPools/wif-demo-pool/subject/service-account-identity-from-idp
```

**How it works:**
- Matches the exact `sub` claim from the JWT
- Grants permissions to ONE specific external identity
- Most granular access control

**JWT requirement:**
The JWT must have `"sub": "service-account-identity-from-idp"` claim to match.

---

## Migration Steps

### 1. Backup Current State (Optional)
```bash
terraform state pull > state-backup.json
```

### 2. Update Terraform Files
- **main.tf**: Remove 3 resources, add 1 resource, update 1 resource
- **variables.tf**: Remove `service_account_id`, add `oidc_subject`
- **outputs.tf**: Remove `service_account_email`

### 3. Update Go Code
- Remove `ImpersonateSAEmail` field, add `Principal` field (optional)
- Remove `ServiceAccountImpersonationURL` from config

### 4. Apply Changes
```bash
# Review changes
terraform plan

# Apply (removes SA, adds direct binding)
terraform apply

# Rebuild Go binary
go build -o wif-demo main.go

# Test
./wif-demo
```

### 5. Expected Output
```
✅ 1. Configuration loaded successfully.
✅ 2. GCP Access Token Obtained (Expires: 2025-11-25T13:45:00Z)
🔍 3. Listing instances in project **patmarti-1**, zone **us-central1-a**...
✅ Found 0 Compute Engine instances.
```

---

## Expected Terraform Plan

```
Terraform will perform the following actions:

  # google_project_iam_member.federated_compute_viewer will be created
  + resource "google_project_iam_member" "federated_compute_viewer" {
      + member  = "principal://iam.googleapis.com/projects/925104043997/locations/global/workloadIdentityPools/wif-demo-pool/subject/service-account-identity-from-idp"
      + project = "patmarti-1"
      + role    = "roles/compute.viewer"
    }

  # google_project_iam_member.sa_compute_viewer will be destroyed
  - resource "google_project_iam_member" "sa_compute_viewer"

  # google_service_account.wif_sa will be destroyed
  - resource "google_service_account" "wif_sa"

  # google_service_account_iam_member.workload_identity_user will be destroyed
  - resource "google_service_account_iam_member" "workload_identity_user"

  # local_file.config_yaml will be updated in-place
  ~ resource "local_file" "config_yaml"

Plan: 1 to add, 1 to change, 3 to destroy.
```

---

## Comparison Table

| Aspect | Service Account Impersonation | Direct Principal Access |
|--------|------------------------------|------------------------|
| **API Calls** | 3 (STS + Impersonation + API) | 2 (STS + API) |
| **Latency** | Higher (~100ms extra) | Lower |
| **IAM Bindings** | 2 bindings | 1 binding |
| **Identity in Logs** | Service Account email | Federated principal identifier |
| **Service Account Required** | Yes | No |
| **Complexity** | Higher | Lower |

---

## When to Use Each Approach

### Use Service Account Impersonation When:
- Working with VPC Service Controls
- Need Cloud Run invoke permissions
- Need custom token lifetimes
- Want centralized audit trail through SA

### Use Direct Principal Access When:
- Simplicity is priority
- Need better per-identity attribution
- Want faster authentication (lower latency)
- Modern GCP-native workloads