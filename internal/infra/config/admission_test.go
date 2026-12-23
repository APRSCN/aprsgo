package config

import "testing"

func TestAdmissionSnapshotOwnsPatterns(t *testing.T) {
	cfg := StaticConfig{}
	cfg.Server.ID, cfg.Server.QProtocolID = "FIRST", "A"
	cfg.Server.DisallowLoginCall, cfg.Server.DisallowSourceCall = []string{"LOGIN*"}, []string{"SOURCE*"}
	Set(cfg)
	first := Admission()
	first.LoginPatterns[0], first.SourcePatterns[0] = "EDITED", "EDITED"
	current := Admission()
	if current.LoginPatterns[0] != "LOGIN*" || current.SourcePatterns[0] != "SOURCE*" {
		t.Fatal("admission snapshot exposed mutable configuration")
	}
	cfg.Server.ID, cfg.Server.QProtocolID = "SECOND", "B"
	Set(cfg)
	if first.ServerID != "FIRST" || first.QProtocolID != "A" || Admission().ServerID != "SECOND" {
		t.Fatal("reload changed an already captured policy")
	}
}
