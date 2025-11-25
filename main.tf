terraform {
  required_version = ">= 1.0"
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
    tls = {
      source  = "hashicorp/tls"
      version = "~> 4.0"
    }
    local = {
      source  = "hashicorp/local"
      version = "~> 2.0"
    }
    external = {
      source  = "hashicorp/external"
      version = "~> 2.0"
    }
  }
}

provider "google" {
  project = var.project_id
  region  = var.region
}

# Enable required APIs
resource "google_project_service" "iam_credentials_api" {
  project = var.project_id
  service = "iamcredentials.googleapis.com"

  disable_on_destroy = false
}

# Generate RSA keypair for OIDC JWT signing
resource "tls_private_key" "oidc_key" {
  algorithm = "RSA"
  rsa_bits  = 2048
}

# Save private key to file
resource "local_file" "private_key" {
  content         = tls_private_key.oidc_key.private_key_pem
  filename        = "${path.module}/private_key.pem"
  file_permission = "0600"
}

# Save public key to file (for reference)
resource "local_file" "public_key" {
  content         = tls_private_key.oidc_key.public_key_pem
  filename        = "${path.module}/public_key.pem"
  file_permission = "0644"
}

# Create Workload Identity Pool
resource "google_iam_workload_identity_pool" "pool" {
  workload_identity_pool_id = var.pool_id
  display_name              = "WIF Demo Pool"
  description               = "Workload Identity Pool for WIF demonstration"
  project                   = var.project_id
}

# Generate JWKS (JSON Web Key Set) from the public key
data "external" "jwks" {
  program = ["bash", "-c", <<-EOT
    set -e
    PUBLIC_KEY_FILE="$0"
    MODULUS=$(openssl rsa -pubin -in "$PUBLIC_KEY_FILE" -noout -modulus 2>/dev/null | sed 's/Modulus=//' | xxd -r -p | base64 | tr -d '\n=' | tr '+/' '-_')
    EXPONENT="AQAB"
    JWKS='{"keys":[{"kty":"RSA","use":"sig","kid":"key-1","alg":"RS256","n":"'$MODULUS'","e":"'$EXPONENT'"}]}'
    echo "{\"jwks\":$(echo "$JWKS" | jq -Rs .)}"
  EOT
  , local_file.public_key.filename]

  depends_on = [local_file.public_key]
}

locals {
  issuer_uri = var.issuer_uri
}

# Create OIDC Provider in the pool with embedded JWKS
resource "google_iam_workload_identity_pool_provider" "oidc_provider" {
  workload_identity_pool_id          = google_iam_workload_identity_pool.pool.workload_identity_pool_id
  workload_identity_pool_provider_id = var.provider_id
  display_name                       = "OIDC Provider"
  description                        = "OIDC provider for WIF demonstration"
  project                            = var.project_id

  attribute_mapping = {
    "google.subject" = "assertion.sub"
    "attribute.aud"  = "assertion.aud"
    "attribute.iss"  = "assertion.iss"
  }

  oidc {
    issuer_uri        = local.issuer_uri
    allowed_audiences = var.allowed_audiences
    # Provide JWKS directly - Google won't fetch from issuer_uri
    jwks_json = data.external.jwks.result.jwks
  }
}

# Grant Compute Engine Viewer role directly to the specific federated principal
resource "google_project_iam_member" "federated_compute_viewer" {
  project = var.project_id
  role    = "roles/compute.viewer"
  # Specific principal - grants to the exact subject from JWT
  member  = "principal://iam.googleapis.com/${google_iam_workload_identity_pool.pool.name}/subject/${var.oidc_subject}"
}

# Generate config.yaml for the Go application
resource "local_file" "config_yaml" {
  content = yamlencode({
    gcp = {
      project_id = var.project_id
      zone       = var.zone
    }
    workload_identity = {
      pool_id     = google_iam_workload_identity_pool.pool.name
      provider_id = var.provider_id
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
