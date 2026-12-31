package models

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Floor struct {
	ID        primitive.ObjectID `bson:"_id,omitempty"`
	FloorName string             `bson:"floorName"`
	Residents []string           `bson:"residents"`
	Tasks     []Task             `bson:"tasks"`
	Rooms     []Room             `bson:"rooms"`
	Votings   []Voting           `bson:"votings"`
}

type Task struct {
	ID             string    `bson:"id"`
	Name           string    `bson:"name"`
	AssignedTo     int       `bson:"assignedTo"`
	Reminders      int       `bson:"reminders"`
	AssignmentDate time.Time `bson:"assignmentDate"`
}

type Room struct {
	ID       int      `bson:"id"`
	Number   string   `bson:"number"`
	Order    int      `bson:"order"`
	Resident Resident `bson:"resident"`
}

type Resident struct {
	ID            string `bson:"id"`
	Name          string `bson:"name"`
	Available     bool   `bson:"available"`
	ExpoPushToken string `bson:"expoPushToken"`
}

type Voting struct {
	ID           int           `bson:"id"`
	Type         string        `bson:"type"`
	Data         Task          `bson:"data"`
	Accepts      []string      `bson:"accepts"`
	Rejects      []string      `bson:"rejects"`
	LaunchDate   time.Time     `bson:"date"`
	VotingWindow time.Duration `bson:"votingWindow"`
	CreatedBy    string        `bson:"createdBy"`
}

type UserProfile struct {
	ID         int64  `json:"id"`
	Username   string `json:"username"`
	Email      string `json:"email"`
	FloorID    string `json:"floorId"`
	OID        int64  `json:"oid"`
	AuthServer string `json:"authServer"`
}

type GetFloorResponse struct {
	Floor       Floor       `json:"floor"`
	UserProfile UserProfile `json:"userprofile"`
}

type RegisterTokenRequest struct {
	ExpoPushToken string `json:"expoPushToken"`
	FloorID       string `json:"floorId"`
	UserID        string `json:"userId"`
}
