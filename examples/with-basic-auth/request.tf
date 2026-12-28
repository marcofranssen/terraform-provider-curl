variable "username" {
  description = "Username for HTTP Basic authentication"
  type        = string
}

variable "password" {
  description = "Password for HTTP Basic authentication"
  type        = string
  sensitive   = true
}

data "curl_request" "example" {
  uri         = "https://example.com/api"
  http_method = "GET"
  basic_auth = {
    username = var.username
    password = var.password
  }
}
