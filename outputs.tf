output "service_account_email" {
  description = "Service Account email for impersonation"
  value       = google_service_account.wif_sa.email
}

output "workload_identity_pool" {
  description = "Workload Identity Pool name"
  value       = google_iam_workload_identity_pool.pool.name
}

output "setup_complete" {
  description = "Next steps"
  value       = "IAM permissions may take 60-80 seconds to propagate. Then run: go build -o wif-demo main.go && ./wif-demo"
}
