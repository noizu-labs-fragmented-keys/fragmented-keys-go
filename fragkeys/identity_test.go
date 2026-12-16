package fragkeys

import "testing"

func TestIdentityAccessorsAndVtags(t *testing.T) {
	_, ctx := testEnv(t)

	user := NewStandardTag("User", "42", WithPrefix("GNP"), WithVersion(1748000000000))
	city := NewConstantTag("City", "chicago", WithVersion(5))

	if user.TagName() != "User" || user.Instance() != "42" || user.Prefix() != "GNP" {
		t.Fatalf("accessors = %q %q %q", user.TagName(), user.Instance(), user.Prefix())
	}
	if user.Name() != "User_42GNP" {
		t.Fatalf("Name() = %q (accessors must not change it)", user.Name())
	}

	got, err := NewKey("Dashboard", user, city).Vtags(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"User:42@v1748000000000.0", "City:chicago@v5.0"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("Vtags = %q, want %q", got, want)
	}

	if err := user.Increment(ctx); err != nil {
		t.Fatal(err)
	}
	s, ok, err := Vtag(ctx, user)
	if err != nil || !ok || s != "User:42@v1748000000000.1" {
		t.Fatalf("after Increment Vtag = %q ok=%v err=%v", s, ok, err)
	}
}
