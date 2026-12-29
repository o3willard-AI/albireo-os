package main

// The vectors are OpenSSL's, generated with
//
//	openssl passwd -6 -salt <salt> <password>
//
// so this test is independent of the implementation it checks: if the two ever
// disagree, one of them is wrong and it is not OpenSSL. OpenSSL's own output is
// also the reason the default 5000 rounds are not written into the hash, and the
// reason a salt is cut at 16 characters.

import (
	"strings"
	"testing"
)

func TestSHA512CryptMatchesOpenSSL(t *testing.T) {
	cases := []struct {
		password string
		salt     string
		want     string
	}{
		{"albireo", "albireosalt", "$6$albireosalt$tLgdRQMOs2Y4GSKpN28sV.awLP/kMvfc2iyIVDXb9X2JG/X9E07TtKS/xqENZcsA8fstBtgtgnpdlfSuEWfAP0"},
		{"correct horse battery staple", "saltsalt", "$6$saltsalt$CPgxBHZBXfhC6lX1yxpdEsbQfXmg3WXVj8AoVwyNFLfb5AtbfM8k6A8yehv1z6sgzoH/DUIs7YK9hVnGhTjhW/"},
		{"pass word with spaces", "AB12cd34", "$6$AB12cd34$ZhxBJ2dmsMit7LaGi1xzZclKjGfAQTjK283PImgDdhmW5hbe9zPTlO0/eSKAblJM.KsN5yZuwmkdI11nNJKlS/"},
		{"x", "rounds5", "$6$rounds5$MXqMCE9OzIYvObvKX60.UY/bne0ArslnvrokWCCV5H1b0TxY1LSoH/YQThHqmV2huyCy8pARKbVXFqOwOXCwu1"},
		{"\u00fcn\u00efcod\u00e9", "nosalt1", "$6$nosalt1$DoiuPuBF13/lJngjj7GRsQR9tF8Dm3YDYIL3/LR2YRVG6mSbMuwQ7qxOgH6GDSaYo94PpmO7LxOb.nLQyM7HW0"},
		{"short", "s", "$6$s$0sSdTNCeLo6WJq07n5jv.oyCwo4I1Ty4J/q0fLoPmY7bZ2oJH0th.Tvomy67lKUe8koc4sfT7IsqkeHfmJfmh0"},
		// A salt longer than 16 characters, where OpenSSL used only the first 16.
		{"another-password", "longsaltvalue0123456789", "$6$longsaltvalue012$5sdVMRHrfLv.4od6Z5VlCw/2dGmyxIFrb2MFKZurwjnCWdF9ubQfhh5Gqj99sW9nWjel4LCGjDX4XLKIHLftq."},
	}
	for _, testCase := range cases {
		got, err := sha512Crypt(testCase.password, testCase.salt)
		if err != nil {
			t.Fatalf("sha512Crypt(%q): %v", testCase.password, err)
		}
		if got != testCase.want {
			t.Errorf("sha512Crypt(%q, %q) =\n  %s\nwant\n  %s", testCase.password, testCase.salt, got, testCase.want)
		}
	}
}

func TestSHA512CryptGeneratedSalt(t *testing.T) {
	first, err := sha512Crypt("hunter2", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := sha512Crypt("hunter2", "")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Error("two hashes with generated salts are identical: the salt is not random")
	}
	for _, hash := range []string{first, second} {
		if !strings.HasPrefix(hash, "$6$") {
			t.Errorf("hash %q is not a SHA-512 crypt hash", hash)
		}
		if err := checkCryptPassword("hunter2", hash); err != nil {
			t.Errorf("checkCryptPassword rejected a hash this package just made: %v", err)
		}
		if err := checkCryptPassword("hunter3", hash); err == nil {
			t.Errorf("checkCryptPassword accepted the wrong password for %s", hash)
		}
	}
}

func TestSHA512CryptRoundTripsItsOwnHash(t *testing.T) {
	// The client sends subiquity a hash and nothing else, so the property that
	// matters is: a hash this package produced verifies against the password and
	// fails against any other.
	for _, password := range []string{"a", "correct horse battery staple", "p\u00e4ssw\u00f6rd \u00e4\u00df \u4f60\u597d"} {
		hash, err := sha512Crypt(password, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := checkCryptPassword(password, hash); err != nil {
			t.Errorf("password %q did not verify against its own hash: %v", password, err)
		}
	}
}
