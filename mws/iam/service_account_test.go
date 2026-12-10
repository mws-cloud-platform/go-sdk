package iam

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

type failingFS struct {
	err error
}

func (f failingFS) Open(string) (fs.File, error) {
	return nil, f.err
}

func assertValidTestServiceAccountKey(t *testing.T, actual ServiceAccountAuthorizedKey) {
	t.Helper()

	require.Equal(t, ServiceAccount{Project: "foo", Name: "bar"}, actual.ServiceAccount)
	require.Equal(t, "default", actual.AuthorizedKey.Name)
	require.Equal(t, getTestPrivateKey(t), actual.AuthorizedKey.PrivateKey)
	require.Equal(t, "2026-01-01 00:00:00 +0000 UTC", actual.AuthorizedKey.ExpirationTime.String())
	require.Equal(t, ES256, actual.AuthorizedKey.Algorithm)
}

func TestServiceAccountAuthorizedKeyFromFile(t *testing.T) {
	actual, err := ServiceAccountAuthorizedKeyFromFile("testdata/serviceAccountAuthorizedKey/key.json")
	require.NoError(t, err)
	assertValidTestServiceAccountKey(t, actual)
}

func TestServiceAccountAuthorizedKeyFromFS(t *testing.T) {
	t.Parallel()

	const home = "home/test"
	validKey, err := testdata.ReadFile("testdata/serviceAccountAuthorizedKey/key.json")
	require.NoError(t, err)

	tests := []struct {
		name            string
		path            string
		filePath        string
		expectHomeCalls int
	}{
		{
			name:            "relative path skips getHome",
			path:            "key.json",
			filePath:        "key.json",
			expectHomeCalls: 0,
		},
		{
			name:            "other user home is not expanded",
			path:            "~user/key.json",
			filePath:        "~user/key.json",
			expectHomeCalls: 0,
		},
		{
			name:            "tilde with slash expands via getHome",
			path:            "~/key.json",
			filePath:        "home/test/key.json",
			expectHomeCalls: 1,
		},
		{
			name:            "tilde with backslash expands via getHome",
			path:            `~\key.json`,
			filePath:        "home/test/key.json",
			expectHomeCalls: 1,
		},
		{
			name:            "tilde with nested path expands via getHome",
			path:            "~/.mws/sa-key.json",
			filePath:        "home/test/.mws/sa-key.json",
			expectHomeCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fsys := fstest.MapFS{
				tt.filePath: &fstest.MapFile{Data: validKey},
			}
			homeCalls := 0
			getHome := func() (string, error) {
				homeCalls++
				return home, nil
			}

			actual, readErr := ServiceAccountAuthorizedKeyFromFS(tt.path, fsys, getHome)
			require.NoError(t, readErr)
			require.Equal(t, tt.expectHomeCalls, homeCalls)
			assertValidTestServiceAccountKey(t, actual)
		})
	}
}

func TestServiceAccountAuthorizedKeyFromFS_Errors(t *testing.T) {
	t.Parallel()

	t.Run("wraps getHome error", func(t *testing.T) {
		t.Parallel()

		homeErr := errors.New("home lookup failed")
		_, err := ServiceAccountAuthorizedKeyFromFS(
			"~/key.json",
			fstest.MapFS{},
			func() (string, error) { return "", homeErr },
		)
		require.ErrorIs(t, err, homeErr)
	})

	t.Run("wraps filesystem error", func(t *testing.T) {
		t.Parallel()

		fsErr := errors.New("storage unavailable")
		_, err := ServiceAccountAuthorizedKeyFromFS(
			"key.json",
			failingFS{err: fsErr},
			func() (string, error) {
				t.Fatal("getHome must not be called")
				return "", nil
			},
		)
		require.ErrorIs(t, err, fsErr)
	})

	t.Run("wraps invalid json error", func(t *testing.T) {
		t.Parallel()

		fsys := fstest.MapFS{
			"bad.json": &fstest.MapFile{Data: []byte("{invalid")},
		}
		_, err := ServiceAccountAuthorizedKeyFromFS("bad.json", fsys, nil)
		require.ErrorContains(t, err, "unmarshal:")
	})
}

func TestServiceAccountAuthorizedKeyFromFS_Defaults(t *testing.T) {
	validKey, err := testdata.ReadFile("testdata/serviceAccountAuthorizedKey/key.json")
	require.NoError(t, err)

	t.Run("nil fs uses OS filesystem without calling getHome", func(t *testing.T) {
		actual, readErr := ServiceAccountAuthorizedKeyFromFS(
			"testdata/serviceAccountAuthorizedKey/key.json",
			nil,
			func() (string, error) {
				t.Fatal("getHome must not be called")
				return "", nil
			},
		)
		require.NoError(t, readErr)
		assertValidTestServiceAccountKey(t, actual)
	})

	t.Run("nil fs expands tilde via custom getHome", func(t *testing.T) {
		homeDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, "key.json"), validKey, 0o600))

		actual, readErr := ServiceAccountAuthorizedKeyFromFS(
			"~/key.json",
			nil,
			func() (string, error) { return homeDir, nil },
		)
		require.NoError(t, readErr)
		assertValidTestServiceAccountKey(t, actual)
	})

	t.Run("nil fs and nil getHome use OS defaults", func(t *testing.T) {
		homeDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(homeDir, "key.json"), validKey, 0o600))
		t.Setenv("HOME", homeDir)

		actual, readErr := ServiceAccountAuthorizedKeyFromFS("~/key.json", nil, nil)
		require.NoError(t, readErr)
		assertValidTestServiceAccountKey(t, actual)
	})
}

func TestServiceAccountAuthorizedKey_UnmarshalJSON(t *testing.T) {
	actual := ServiceAccountAuthorizedKey{}

	data, err := testdata.ReadFile("testdata/serviceAccountAuthorizedKey/key.json")
	require.NoError(t, err)

	err = json.Unmarshal(data, &actual)
	require.NoError(t, err)

	require.Equal(t, ServiceAccount{Project: "foo", Name: "bar"}, actual.ServiceAccount)
	require.Equal(t, "default", actual.AuthorizedKey.Name)
	require.Equal(t, getTestPrivateKey(t), actual.AuthorizedKey.PrivateKey)
	require.Equal(t, "2026-01-01 00:00:00 +0000 UTC", actual.AuthorizedKey.ExpirationTime.String())
	require.Equal(t, ES256, actual.AuthorizedKey.Algorithm)
}

func TestServiceAccountAuthorizedKey_UnmarshalJSON_noExpiration(t *testing.T) {
	actual := ServiceAccountAuthorizedKey{}

	data, err := testdata.ReadFile("testdata/serviceAccountAuthorizedKey/key_no_expiration.json")
	require.NoError(t, err)

	err = json.Unmarshal(data, &actual)
	require.NoError(t, err)

	require.Equal(t, ServiceAccount{Project: "foo", Name: "bar"}, actual.ServiceAccount)
	require.Equal(t, "default", actual.AuthorizedKey.Name)
	require.Equal(t, getTestPrivateKey(t), actual.AuthorizedKey.PrivateKey)
	require.True(t, actual.AuthorizedKey.ExpirationTime.IsZero())
	require.Equal(t, ES256, actual.AuthorizedKey.Algorithm)
}
