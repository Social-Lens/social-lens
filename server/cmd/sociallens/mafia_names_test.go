package main

import (
	"slices"
	"strings"
	"testing"
)

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return out
}

// Each seed draws nine of the fifteen names on its own stream: the same seed
// gives the same names, seats and name sets change across seeds, and the role
// draw is unchanged.
func TestMafiaNamesAreDrawnPerSeed(t *testing.T) {
	if len(cast) != 15 || len(slices.Compact(sortedNames(cast))) != 15 {
		t.Fatalf("expected fifteen distinct names, got %v", cast)
	}
	firstSeat, nameSets := make(map[string]bool), make(map[string]bool)
	for _, seed := range []string{"m1", "m2", "m3", "m4"} {
		c := testMafiaConfig()
		c.Seed, c.RoleCounts = seed, nil
		g, err := newMafia(c, "rules")
		if err != nil {
			t.Fatal(err)
		}
		again, _ := newMafia(c, "rules")
		var names, roles []string
		for i, p := range g.Players {
			names, roles = append(names, p.Name), append(roles, p.Role)
			if again.Players[i].Name != p.Name {
				t.Fatalf("%s: seat %s changed name between two builds", seed, p.ID)
			}
			if !slices.Contains(cast, p.Name) {
				t.Fatalf("%s: %q is not in the cast", seed, p.Name)
			}
		}
		set := sortedNames(names)
		if len(slices.Compact(slices.Clone(set))) != 9 {
			t.Fatalf("%s: names repeat: %v", seed, names)
		}
		want := []string{"mafia", "mafia", "detective", "doctor", "villager", "villager", "villager", "villager", "villager"}
		mafiaShuffle(&mafiaState{RNG: hashSeed(seed)}, want)
		if !slices.Equal(roles, want) {
			t.Fatalf("%s: roles %v, want the draw from the seed alone %v", seed, roles, want)
		}
		t.Logf("%s: %s", seed, strings.Join(names, " "))
		firstSeat[names[0]] = true
		nameSets[strings.Join(set, ",")] = true
	}
	if len(firstSeat) < 2 || len(nameSets) < 2 {
		t.Fatal("seat p1 or the set of names was the same in every game")
	}
}

// Avalon draws its players from the same fifteen names.
func TestAvalonNamesAreDrawnPerSeed(t *testing.T) {
	nameSets := make(map[string]bool)
	for _, seed := range []string{"a1", "a2", "a3", "a4"} {
		g, err := newGame(config{Seed: seed, PlayerCount: 10}, "rules")
		if err != nil {
			t.Fatal(err)
		}
		again, _ := newGame(config{Seed: seed, PlayerCount: 10}, "rules")
		var names []string
		for i, p := range g.Players {
			if p.ID != p.Name || !slices.Contains(cast, p.Name) || again.Players[i].Name != p.Name {
				t.Fatalf("%s: seat %d is %q (id %q)", seed, i, p.Name, p.ID)
			}
			names = append(names, p.Name)
		}
		set := sortedNames(names)
		if len(slices.Compact(slices.Clone(set))) != 10 {
			t.Fatalf("%s: names repeat: %v", seed, names)
		}
		nameSets[strings.Join(set, ",")] = true
	}
	if len(nameSets) < 2 {
		t.Fatal("every Avalon game had the same ten names")
	}
}
