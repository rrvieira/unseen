package settings

import (
	"reflect"
	"testing"
	"time"
)

func valid() Settings {
	return Settings{
		Plex:  Plex{URL: "http://192.168.1.10:32400", Token: "secret"},
		Picks: Picks{Members: []int64{1}, CooldownDays: 7},
	}
}

func TestConfig(t *testing.T) {
	s := valid()
	s.Plex.URL = " http://192.168.1.10:32400/ "
	s.Picks.Members = []int64{1, 2, 1}
	cfg, err := s.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Plex.URL != "http://192.168.1.10:32400" || cfg.Plex.Token != "secret" {
		t.Errorf("Plex = %+v", cfg.Plex)
	}
	if !reflect.DeepEqual(cfg.Members, []int64{1, 2}) || cfg.Cooldown != 7*24*time.Hour {
		t.Errorf("Members %v, Cooldown %v", cfg.Members, cfg.Cooldown)
	}
}

func TestConfigProblems(t *testing.T) {
	_, err := Defaults().Config()
	problems, ok := AsProblems(err)
	if !ok || !reflect.DeepEqual(problems, Problems{"plex.url": "Required", "plex.token": "Required"}) {
		t.Errorf("defaults: %v", err)
	}

	s := valid()
	s.Plex.URL = "192.168.1.10:32400"
	s.Picks.CooldownDays = 400
	_, err = s.Config()
	problems, _ = AsProblems(err)
	if len(problems) != 2 || problems["plex.url"] == "" || problems["picks.cooldownDays"] == "" {
		t.Errorf("problems = %v", problems)
	}

	s = valid()
	s.Picks.CooldownDays = 0
	if _, err := s.Config(); err != nil {
		t.Errorf("no cooldown: %v", err)
	}
}

func TestUpdateKeepsTheToken(t *testing.T) {
	cur := valid()
	next, _ := cur.Redacted()
	next.Picks.CooldownDays = 14
	got, err := cur.Update(next)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plex.Token != "secret" || got.Picks.CooldownDays != 14 {
		t.Errorf("Update = %+v", got)
	}

	// Another address needs the token again.
	next.Plex.URL = "http://elsewhere:32400"
	if _, err := cur.Update(next); err == nil {
		t.Error("the token went to another address")
	}
	next.Plex.Token = "other"
	if got, err := cur.Update(next); err != nil || got.Plex.Token != "other" {
		t.Errorf("Update = %+v, %v", got, err)
	}
}

func TestPlexConnection(t *testing.T) {
	cur := valid()
	cfg, err := cur.PlexConnection(Plex{URL: "http://192.168.1.10:32400/"})
	if err != nil || cfg.Token != "secret" {
		t.Errorf("same address: %+v, %v", cfg, err)
	}
	if _, err := cur.PlexConnection(Plex{URL: "http://elsewhere:32400"}); err == nil {
		t.Error("the saved token was tested against another address")
	}
}

func TestRedacted(t *testing.T) {
	s, set := valid().Redacted()
	if s.Plex.Token != "" || !set["plex.token"] {
		t.Errorf("Redacted = %+v, %v", s, set)
	}
}
