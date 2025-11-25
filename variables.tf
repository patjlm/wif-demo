variable "project_id" {
  description = "GCP Project ID where the Workload Identity Pool will be created"
  type        = string
  default     = "patmarti-1"
}

variable "project_number" {
  description = "GCP Project Number"
  type        = string
  default     = "925104043997"
}

variable "region" {
  description = "GCP region for resources"
  type        = string
  default     = "us-central1"
}

variable "zone" {
  description = "GCP zone for Compute Engine operations"
  type        = string
  default     = "us-central1-a"
}

variable "pool_id" {
  description = "Workload Identity Pool ID"
  type        = string
  default     = "wif-demo"
}

variable "provider_id" {
  description = "OIDC Provider ID within the pool"
  type        = string
  default     = "oidc-provider"
}

variable "issuer_uri" {
  description = "OIDC Issuer URI"
  type        = string
  default     = "https://my.identityprovider.com/issuer"
}

variable "allowed_audiences" {
  description = "Allowed audiences for OIDC tokens"
  type        = list(string)
  default     = ["gcp-client-id"]
}

variable "oidc_subject" {
  description = "OIDC subject claim (sub) from JWT - represents Kubernetes ServiceAccount"
  type        = string
  default     = "system:serviceaccount:default:wif-demo"
}
