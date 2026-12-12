- Redact is available at {{ .UI_URL }}. Sign in with the administrator e-mail and password you entered when deploying.

- Sign-in only works at the address Redact was deployed for: https://<instance name>.<domain>, with the port when it isn't 443. If {{ .UI_URL }} is a different address, sign-in fails. Delete this application and deploy it again with the domain and port of this catalog's own address.

- Privacy Miner, where AI suggestions are trained and validated, is at {{ .UI_URL }}/miner. Sign in as "admin" with the Privacy Miner password you entered when deploying.

- Usage reporting: Usage reporting in Redact's admin menu ({{ .UI_URL }}/call-home) shows when usage was last reported to Elinar. If it shows an error, check that the host reaches https://mothership.elinar.com, through the proxy if one was given, and that the host clock is correct.
