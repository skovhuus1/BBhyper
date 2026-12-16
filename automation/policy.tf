terraform {
  required_providers {
    bbhyper = {
      source  = "bbhyper.local/platform/bbhyper"
      version = "0.1.0"
    }
  }
}

variable "policy_id" { type = string }
variable "policy_name" { type = string }
variable "minimum_free_gib" { type = number }

resource "bbhyper_storage_policy" "managed" {
  policy_id        = var.policy_id
  name             = var.policy_name
  minimum_free_gib = var.minimum_free_gib
}
