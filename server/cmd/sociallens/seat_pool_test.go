package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"testing"
)

func poolModels(n int) []connection {
	models := make([]connection, n)
	for i := range models {
		models[i] = connection{Provider: fmt.Sprintf("m%d", i), Model: fmt.Sprintf("m%d", i), Mode: "api"}
	}
	return models
}

// Every drawn model gets one seat, and each remaining seat draws one of the
// drawn models with equal probability, so with seven models and nine seats a
// model holds one to three seats. The seats are shuffled, the draw follows the
// seed, and names and roles stay as they are without a pool.
func TestSeatPoolSeatsEveryModelThenDrawsTheRest(t *testing.T) {
	const games = 7000
	seats, first, triple := make([]int, 7), make([]int, 7), 0
	for n := range games {
		c := testMafiaConfig()
		c.Seed, c.RoleCounts = fmt.Sprintf("pool-%d", n), nil
		c.SeatPool = &seatPool{Models: poolModels(7), Use: 7}
		g, err := newMafia(c, "rules")
		if err != nil {
			t.Fatal(err)
		}
		pool := g.Config.SeatPool
		if !slices.Equal(pool.Drawn, []int{0, 1, 2, 3, 4, 5, 6}) || pool.Draw != seatDraw || c.SeatPool.Drawn != nil {
			t.Fatalf("%s drew %v with %q", c.Seed, pool.Drawn, pool.Draw)
		}
		held := make([]int, 7)
		for _, p := range g.Players {
			k := int(p.Connection.Provider[1] - '0')
			if g.Config.Assignments[p.ID].Provider != p.Connection.Provider {
				t.Fatalf("%s seat %s does not match its assignment", c.Seed, p.ID)
			}
			held[k]++
			seats[k]++
		}
		first[int(g.Players[0].Connection.Provider[1]-'0')]++
		for k, count := range held {
			if count < 1 || count > 3 {
				t.Fatalf("%s: model %d holds %d seats", c.Seed, k, count)
			}
			if count == 3 {
				triple++
			}
		}
		if n < 20 {
			again, _ := newMafia(c, "rules")
			plain := c
			plain.SeatPool = nil
			fixed, err := newMafia(plain, "rules")
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range g.Players {
				if again.Players[i].Connection.Provider != p.Connection.Provider || fixed.Players[i].Name != p.Name || fixed.Players[i].Role != p.Role {
					t.Fatalf("%s seat %s changed: %+v, %+v, %+v", c.Seed, p.ID, p, again.Players[i], fixed.Players[i])
				}
			}
		}
	}
	// Each model gets a seventh of the seats and of the first seats. Both extra
	// seats go to the same model in a seventh of the games.
	for k := range 7 {
		share, lead := float64(seats[k])/(9*games), float64(first[k])/games
		if math.Abs(share-1.0/7) > 0.006 || math.Abs(lead-1.0/7) > 0.015 {
			t.Errorf("model %d: %.3f of seats, first seat in %.3f of games", k, share, lead)
		}
	}
	if rate := float64(triple) / games; math.Abs(rate-1.0/7) > 0.015 {
		t.Errorf("a model held three seats in %.3f of games", rate)
	}
}

// A pool that uses fewer models than it lists still seats every drawn model.
func TestSeatPoolSeatsEveryDrawnModel(t *testing.T) {
	for n := range 500 {
		c := testMafiaConfig()
		c.Seed, c.RoleCounts = fmt.Sprintf("six-%d", n), nil
		c.SeatPool = &seatPool{Models: poolModels(7), Use: 6}
		g, err := newMafia(c, "rules")
		if err != nil {
			t.Fatal(err)
		}
		held := make(map[string]int)
		for _, p := range g.Players {
			held[p.Connection.Provider]++
		}
		for _, k := range g.Config.SeatPool.Drawn {
			if held[fmt.Sprintf("m%d", k)] == 0 {
				t.Fatalf("%s: drawn model %d has no seat", c.Seed, k)
			}
		}
		if len(held) != 6 {
			t.Fatalf("%s seated %d models", c.Seed, len(held))
		}
	}
	c := testMafiaConfig()
	c.SeatPool = &seatPool{Models: poolModels(10), Use: 10}
	if _, err := newMafia(c, "rules"); err == nil {
		t.Fatal("a pool using more models than seats was accepted")
	}
}

func TestSeatPoolIsChecked(t *testing.T) {
	for name, pool := range map[string]*seatPool{
		"uses none":     {Models: poolModels(3), Use: 0},
		"uses too many": {Models: poolModels(3), Use: 4},
		"repeats":       {Models: append(poolModels(2), poolModels(1)...), Use: 2},
		"no model name": {Models: []connection{{Provider: "m0", Mode: "api"}}, Use: 1},
	} {
		c := testMafiaConfig()
		c.SeatPool = pool
		if _, err := newMafia(c, "rules"); err == nil {
			t.Errorf("%s: the seat pool was accepted", name)
		}
	}
	c := liveMafia("m0")
	c.SeatPool = &seatPool{Models: poolModels(2), Use: 1}
	if _, err := newMafia(c, "rules"); err == nil {
		t.Error("assignments and a seat pool were accepted together")
	}
	if _, err := newGame(config{Seed: "a", PlayerCount: 5, SeatPool: &seatPool{Models: poolModels(2), Use: 3}}, "rules"); err == nil {
		t.Error("Avalon accepted a seat pool that uses more models than it lists")
	}
}

// A live game checks every pool model when it is created, not only the ones it
// drew, and saves the pool with the drawn models beside the seat connections.
func TestLiveGameChecksAndSavesTheSeatPool(t *testing.T) {
	models, err := newGenerators(writeManifest(t, `{"servers":[
		{"provider":"one","model":"one","baseUrl":"http://127.0.0.1:1/v1","maxOutputTokens":1234},
		{"provider":"two","model":"two","baseUrl":"http://127.0.0.1:2/v1"}]}`), 4)
	if err != nil {
		t.Fatal(err)
	}
	s, err := newScheduler(context.Background(), t.TempDir(), "", "rules", models, 3)
	if err != nil {
		t.Fatal(err)
	}
	c := liveMafia("one")
	c.Assignments = nil
	c.SeatPool = &seatPool{Models: []connection{{Provider: "one", Model: "one", Mode: "api"}, {Provider: "ghost", Model: "ghost", Mode: "api"}}, Use: 1}
	if _, err := s.createKind("mafia", c); err == nil {
		t.Fatal("a pool with an unknown provider was accepted")
	}
	c.SeatPool.Models[1] = connection{Provider: "two", Model: "two", Mode: "api"}
	id, err := s.createKind("mafia", c)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _ := s.get(id)
	var g game
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	pool := g.Config.SeatPool
	if pool == nil || len(pool.Models) != 2 || len(pool.Drawn) != 1 {
		t.Fatalf("saved pool %+v", pool)
	}
	want := pool.Models[pool.Drawn[0]].Provider
	for _, p := range g.Players {
		if p.Connection.Provider != want || g.Config.Assignments[p.ID].Provider != want {
			t.Fatalf("seat %s uses %s, want %s", p.ID, p.Connection.Provider, want)
		}
		if want == "one" && p.Connection.MaxOutputTokens != 1234 {
			t.Fatalf("seat %s was not configured: %+v", p.ID, p.Connection)
		}
	}
}
