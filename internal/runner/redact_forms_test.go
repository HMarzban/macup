package runner

import "testing"

func TestRedactSecretsCommonForms(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// JSON keys
		{`{"token":"abc123def456"}`, `{"token":"[REDACTED]"}`},
		{`{"auth_token": "abc123", "name": "pkg"}`, `{"auth_token": "[REDACTED]", "name": "pkg"}`},
		{`"Password": "two words \"and\" quotes"`, `"Password": "[REDACTED]"`},
		{`{"client_secret":"abc123"}`, `{"client_secret":"[REDACTED]"}`},
		// flags that take the secret as the next word
		{`npm publish --token abc123def456`, `npm publish --token [REDACTED]`},
		{`cmd --password "correct horse battery" -v`, `cmd --password "[REDACTED]" -v`},
		{`cmd --auth-token 'abc 123' --api-key zzz999`, `cmd --auth-token '[REDACTED]' --api-key [REDACTED]`},
		// quoted values with spaces
		{`PASSWORD="correct horse battery" next`, `PASSWORD="[REDACTED]" next`},
		{`client_secret: 'correct horse battery'`, `client_secret: '[REDACTED]'`},
		{`TOKEN="unterminated`, `TOKEN="[REDACTED]`},
		// Hugging Face
		{`using hf_AbCdEfGhIjKlMnOpQrStUvWxYz01234567 now`, `using [REDACTED_TOKEN] now`},
		// ordinary lines stay as they are
		{`docker login --password-stdin ghcr.io`, `docker login --password-stdin ghcr.io`},
		{`--token-file /tmp/t`, `--token-file /tmp/t`},
		{`{"version": "1.2.3", "tokenizers": 2}`, `{"version": "1.2.3", "tokenizers": 2}`},
		{`downloading hf_hub_download helper`, `downloading hf_hub_download helper`},
	} {
		got := RedactSecrets(tc.in)
		if got != tc.want {
			t.Errorf("RedactSecrets(%s)\n got %s\nwant %s", tc.in, got, tc.want)
		}
		if again := RedactSecrets(got); again != got {
			t.Errorf("not stable: %s -> %s", got, again)
		}
	}
}
