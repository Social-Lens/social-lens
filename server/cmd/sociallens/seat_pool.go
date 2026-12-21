package main

import (
	"errors"
	"fmt"
	"slices"
)

// seatPool seats models by the seed instead of by fixed assignments. Use models
// are drawn from Models without replacement. Each drawn model gets one seat, and
// each remaining seat draws one of the drawn models, each with equal probability
// and independently of the other seats. The seats are then shuffled, so a model
// may hold several seats but never none.
type seatPool struct {
	Models []connection `json:"models"`
	Use    int          `json:"use"`
	// Drawn holds the positions in Models of the models drawn for the game, in
	// ascending order. It is set when the game is created.
	Drawn []int `json:"drawn,omitempty"`
	// Draw names the seat rule. Games saved before it existed seated every seat
	// independently, so a drawn model could get no seat.
	Draw string `json:"draw,omitempty"`
}

const seatDraw = "each-model-once-v2"

// drawSeats fills the assignments of seats p1 to pN from the seat pool. The
// draw uses its own stream of the seed, so names and roles do not change.
func drawSeats(c *config, n int) error {
	if c.SeatPool == nil {
		return nil
	}
	if len(c.Assignments) > 0 {
		return errors.New("use either assignments or a seat pool, not both")
	}
	pool := *c.SeatPool
	if pool.Use < 1 || pool.Use > len(pool.Models) {
		return errors.New("a seat pool must use from 1 model to the number of models it lists")
	}
	if pool.Use > n {
		return fmt.Errorf("a seat pool can use at most one model per seat, %d here", n)
	}
	seen := make(map[[2]string]bool, len(pool.Models))
	for _, m := range pool.Models {
		key := [2]string{m.Provider, m.Model}
		if m.Provider == "" || m.Model == "" || seen[key] {
			return errors.New("list each seat pool model once, with its provider and model")
		}
		seen[key] = true
	}
	rng := &mafiaState{RNG: hashSeed(c.Seed + ":seat-pool")}
	order := make([]int, len(pool.Models))
	for i := range order {
		order[i] = i
	}
	for i := len(order) - 1; i > 0; i-- {
		j := rng.random(i + 1)
		order[i], order[j] = order[j], order[i]
	}
	pool.Drawn = slices.Clone(order[:pool.Use])
	slices.Sort(pool.Drawn)
	seats := slices.Clone(pool.Drawn)
	for len(seats) < n {
		seats = append(seats, pool.Drawn[rng.random(pool.Use)])
	}
	for i := len(seats) - 1; i > 0; i-- {
		j := rng.random(i + 1)
		seats[i], seats[j] = seats[j], seats[i]
	}
	c.Assignments = make(map[string]connection, n)
	for i, model := range seats {
		c.Assignments[fmt.Sprintf("p%d", i+1)] = pool.Models[model]
	}
	pool.Draw = seatDraw
	c.SeatPool = &pool
	return nil
}
