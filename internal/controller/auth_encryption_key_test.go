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
	config := "[DEFAULT]\n" +
		"auth_encryption_key=current-key\n" +
		"auth_encryption_old_keys=old-key-1\n" +
		"auth_encryption_old_keys=old-key-2\n"

	primaryKey, oldKeys := parseAuthEncryptionKeys(config)

	if primaryKey != "current-key" {
		t.Fatalf("expected current-key, got %q", primaryKey)
	}
	expectedOldKeys := []string{"old-key-1", "old-key-2"}
	if !reflect.DeepEqual(oldKeys, expectedOldKeys) {
		t.Fatalf("expected %v, got %v", expectedOldKeys, oldKeys)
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
