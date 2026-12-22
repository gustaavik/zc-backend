// Package analytics gives admins usage numbers, and records how many minutes a day each user is online.
package analytics

import (
	"context"
	"time"
)

type Stats struct {
	Users, Users7d, Users30d                 int
	Active1d, Active7d, Active30d, OnlineNow int
	AvgMinutes                               float64 // per active user per day, last 30 days
	Messages, Messages7d, Messages30d        int
	Posts, Posts30d, Comments, Comments30d   int
	Days                                     []Day // last 30 days, oldest first
}

type Day struct {
	Day                       time.Time
	Signups, Active, Messages int
}

type Repository interface {
	Stats(ctx context.Context) (Stats, error)
	// Record adds one minute of activity today for each user.
	Record(ctx context.Context, users []string) error
	// Prune deletes activity older than the 30 days the stats use, as the privacy policy promises.
	Prune(ctx context.Context) error
	IsAdmin(ctx context.Context, user string) (bool, error)
}
