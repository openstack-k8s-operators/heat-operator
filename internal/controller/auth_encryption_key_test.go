/*

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"reflect"
	"testing"
)

func TestParseAuthEncryptionKeys(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		primary string
		oldKeys []string
	}{
		{
			name: "multi-line old keys",
			config: "[DEFAULT]\n" +
				"auth_encryption_key=current-key\n" +
				"auth_encryption_old_keys=old-key-1\n" +
				"auth_encryption_old_keys=old-key-2\n",
			primary: "current-key",
			oldKeys: []string{"old-key-2"},
		},
		{
			name: "comma separated old keys with base64 padding",
			config: "[DEFAULT]\n" +
				"auth_encryption_key=dGVzdA==\n" +
				"auth_encryption_old_keys=b2xkMQ==,b2xkMg==\n",
			primary: "dGVzdA==",
			oldKeys: []string{"b2xkMQ==", "b2xkMg=="},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			primaryKey, oldKeys := parseAuthEncryptionKeys(tt.config)
			if primaryKey != tt.primary {
				t.Fatalf("expected %q, got %q", tt.primary, primaryKey)
			}
			if !reflect.DeepEqual(oldKeys, tt.oldKeys) {
				t.Fatalf("expected %v, got %v", tt.oldKeys, oldKeys)
			}
		})
	}
}

func TestMergeAuthEncryptionOldKeys(t *testing.T) {
	oldKeys := mergeAuthEncryptionOldKeys(
		"deployed-key",
		[]string{"older-key", "deployed-key"},
		"current-key",
	)

	expectedOldKeys := []string{"deployed-key", "older-key"}
	if !reflect.DeepEqual(oldKeys, expectedOldKeys) {
		t.Fatalf("expected %v, got %v", expectedOldKeys, oldKeys)
	}
}
