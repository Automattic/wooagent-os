package orderctx

import "testing"

func TestFirstName(t *testing.T) {
	cases := []struct {
		name     string
		billing  string
		shipping string
		want     string
	}{
		{"standard billing name", "Maria Rodriguez", "", "Maria"},
		{"empty billing, has shipping", "", "Tom Lee", "Tom"},
		{"guest order, no name anywhere", "", "", "the customer"},
		{"single name, no surname", "Madonna", "", "Madonna"},
		{"hyphenated first name", "Anne-Marie Smith", "", "Anne-Marie"},
		{"multi-word given name", "Maria del Carmen Rodriguez", "", "Maria"},
		{"all-caps preserved", "JOHN SMITH", "", "JOHN"},
		{"surrounding whitespace stripped", "  Bob Jones  ", "", "Bob"},
		{"whitespace-only billing falls back", "   ", "", "the customer"},
		{"whitespace-only billing, has shipping", "   ", "Tom Lee", "Tom"},
		{"non-breaking space separator", "Maria\u00a0Rodriguez", "", "Maria"},
		{"tab separator", "Maria\tRodriguez", "", "Maria"},
		{"email address as name", "maria@example.com", "", "the customer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FirstName(tc.billing, tc.shipping)
			if got != tc.want {
				t.Errorf("FirstName(%q, %q) = %q; want %q", tc.billing, tc.shipping, got, tc.want)
			}
		})
	}
}
