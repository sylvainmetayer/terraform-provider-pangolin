# Redact secrets, e-mail addresses and French IBANs in every AI request.
resource "pangolin_ai_guardrail" "org" {
  secrets_action = "redact"

  pii_detectors = {
    EMAIL       = { action = "redact" }
    CREDIT_CARD = { action = "block" }
  }

  regex_rules = [{
    name        = "French IBAN"
    pattern     = "\\bFR\\d{2}(?: ?[0-9A-Z]{4}){5} ?[0-9A-Z]{3}\\b"
    flags       = "i"
    action      = "redact"
    entity_type = "IBAN"
  }]
}
