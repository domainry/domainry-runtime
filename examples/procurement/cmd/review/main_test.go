package main

import "testing"

func TestLocalEnvironment(t *testing.T) {
	env := map[string]string{
		"APP_ENV":               "development",
		"DATABASE_DRIVER":       "sqlite",
		"HTTP_PUBLIC_ADDR":      "127.0.0.1:8196",
		"AUTH_DEFAULT_PASSWORD": "example",
	}
	get := func(key string) string { return env[key] }
	if !localEnvironment(get) {
		t.Fatal("local launch rejected")
	}
	for key, value := range map[string]string{
		"APP_ENV":               "production",
		"DATABASE_DRIVER":       "postgres",
		"HTTP_PUBLIC_ADDR":      "0.0.0.0:8196",
		"HTTP_MANAGEMENT_ADDR":  "0.0.0.0:8181",
		"HTTP_OPS_ADDR":         ":8082",
		"AUTH_DEFAULT_PASSWORD": "",
	} {
		original := env[key]
		env[key] = value
		if localEnvironment(get) {
			t.Errorf("accepted unsafe %s", key)
		}
		env[key] = original
	}
}
