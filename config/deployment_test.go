package config

import "testing"

func TestRestoreScenarioSettings(t *testing.T) {
	t.Setenv("PROVING_GROUND_DATABASE_URL", "postgresql:///copy")
	t.Setenv("PROVING_GROUND_RECOVERY_GENERATION", "test")
	t.Setenv("PROVING_GROUND_READ_ONLY", "false")
	t.Setenv("PROVING_GROUND_RESTORE_SCENARIO_TEST", "true")
	t.Setenv("PROVING_GROUND_RESTORED_ARTIFACT_ROOT", "/isolated")
	t.Setenv("PROVING_GROUND_RESTORED_MANIFEST_SHA256", "expected")
	settings, err := Database()
	if err != nil || !settings.Isolated() || settings.ReadOnly || !settings.ScenarioTest {
		t.Fatal("scenario verification not isolated", err)
	}
	for _, tc := range []struct{ name, key, value string }{
		{"conflicting modes", "READ_ONLY", "true"},
		{"invalid boolean", "RESTORE_SCENARIO_TEST", "copy"},
		{"live service with recovery root", "RESTORE_SCENARIO_TEST", "false"},
		{"missing root", "RESTORED_ARTIFACT_ROOT", ""},
		{"unpublished point", "RESTORED_ARTIFACT_ROOT", "/isolated/.partial-abc/"},
		{"unpublished dot", "RESTORED_ARTIFACT_ROOT", "/isolated/.partial-abc/."},
		{"unpublished parent", "RESTORED_ARTIFACT_ROOT", "/isolated/.partial-abc/objects/.."},
		{"missing digest", "RESTORED_MANIFEST_SHA256", ""},
		{"missing database", "DATABASE_URL", ""},
		{"missing generation", "RECOVERY_GENERATION", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROVING_GROUND_"+tc.key, tc.value)
			if _, err := Database(); err == nil {
				t.Fatal("invalid restore settings accepted")
			}
		})
	}
}
