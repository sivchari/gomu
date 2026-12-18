package main

import "testing"

func TestDouble(t *testing.T) {
	if double(3) != 6 {
		t.Fatal("double")
	}
}
