package main

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/mongo"

	"github.com/paulj19/wg-planer-backend/config"
	"github.com/paulj19/wg-planer-backend/db/gen"
	"github.com/paulj19/wg-planer-backend/internal/httpx"
	"github.com/paulj19/wg-planer-backend/internal/logger"
	"github.com/paulj19/wg-planer-backend/internal/models"
)

var IsTest bool
var authService AuthService

type services struct {
	taskService TaskService
}

type authTokenVerifier struct {
	svc AuthService
}

func (a authTokenVerifier) VerifyToken(token string) (string, error) {
	return a.svc.verifyToken(token)
}

func main() {
	//TODO handle panics so that the server does not shut down
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	initMongo(ctx)
	defer disconnectMongo(ctx)
	services := services{taskService: TaskUpdateRequest{}}

	cfg := config.DefaultLocalDBConfig()
	dbConn, err := config.OpenDB(ctx, cfg)
	if err != nil {
		logger.Logger.Error("failed to connect to db", slog.Any("error", err))
		os.Exit(1)
	}
	defer dbConn.Close()

	_ = gen.New(dbConn)

	pubKey, err := initAuthServerPubKey()
	if err != nil {
		logger.Logger.Error("Error initing public key", slog.Any("error", err))
		os.Exit(1)
	}

	initAuthService(AuthServiceImpl{pubKey: pubKey})

	mux := http.NewServeMux()

	mux.HandleFunc("/floor/", crudFloor)
	mux.HandleFunc("/post-login", startupInfo)
	mux.HandleFunc("/update-task", services.taskService.HandleTaskUpdate)
	mux.HandleFunc("/register-expo-token", registerExpoPushToken)
	mux.HandleFunc("/remind-task", services.taskService.HandleTaskRemind)
	mux.HandleFunc("/update-availability", HandleAvailabilityStatusChange)
	mux.HandleFunc("/generate-code", HandleCodeGeneration)
	mux.HandleFunc("/submit-code", HandleCodeSubmit)
	mux.HandleFunc("/add-newResident", HandleAddNewResident)
	mux.HandleFunc("/create-del-task", HandleTaskCreateDelete)
	mux.HandleFunc("/update-voting", HandleTaskVotingResponse)

	authenticatedMux := httpx.AuthMiddleware(
		authTokenVerifier{svc: authService},
		"/floor/",
		"/submit-code",
		"/add-newResident",
	)(mux)

	logger.Logger.Info("Server running", "port", 8080)
	if err := http.ListenAndServe(":8080", authenticatedMux); err != nil {
		logger.Logger.Error("server failed", slog.Any("error", err))
		os.Exit(1)
	}
}

func initAuthService(as AuthService) {
	authService = as
}

func startupInfo(w http.ResponseWriter, r *http.Request) {
	httpx.CORS(w)
	ctx := r.Context()
	userID, ok := ctx.Value(httpx.UserIDKey).(string)
	if !ok {
		http.Error(w, "Error getting userID from context", http.StatusInternalServerError)
		return
	}
	floor, err := FindFloorByUserID(userID)
	if err != nil {
		if err == mongo.ErrNoDocuments {
			http.Error(w, "Floor not found", http.StatusNotFound)
			return
		}
		http.Error(w, "Error getting floor "+err.Error(), http.StatusInternalServerError)
		return
	}

	// TODO put this as async promise in frontend
	userprofile, err := authService.getUserProfile(r)
	if err != nil {
		http.Error(w, "Error getting user profile "+err.Error(), http.StatusInternalServerError)
		return
	}
	if userprofile == (models.UserProfile{}) {
		http.Error(w, "User not found", http.StatusNotFound)
		return
	}
	getFloorResponse := models.GetFloorResponse{Floor: floor, UserProfile: userprofile}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(getFloorResponse)
}

func crudFloor(w http.ResponseWriter, r *http.Request) {
	httpx.CORS(w)
	switch r.Method {
	case http.MethodPost:
		var floor models.Floor
		err := json.NewDecoder(r.Body).Decode(&floor)
		if err != nil {
			http.Error(w, "Error reading request body, bad format", http.StatusBadRequest)
			return
		}
		for i := range floor.Tasks {
			floor.Tasks[i].AssignedTo = -1
		}
		newFloor, err := insertNewFloor(floor)
		if err != nil {
			http.Error(w, "Error inserting new floor", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(newFloor)
	case http.MethodGet:
		floorId := r.URL.Path[len("/floor/"):]
		floor, err := FindFloor(floorId)
		if err != nil {
			if err == mongo.ErrNoDocuments {
				http.Error(w, "Floor not found", http.StatusNotFound)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(floor)
	case http.MethodOptions:
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS, PUT, DELETE, PATCH")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		w.WriteHeader(http.StatusOK)
	}
}

func registerExpoPushToken(w http.ResponseWriter, r *http.Request) {
	httpx.CORS(w)
	var registerTokenRequest models.RegisterTokenRequest
	err := json.NewDecoder(r.Body).Decode(&registerTokenRequest)
	if err != nil {
		logger.Logger.Error("registerTokenRequest", slog.Any("error", err))
		http.Error(w, fmt.Sprintf("Error reading request body %v", err), http.StatusBadRequest)
		return
	}
	floor, err := FindFloor(registerTokenRequest.FloorID)
	if err != nil {
		logger.Logger.Error("registerTokenRequest getFloor", slog.Any("error", err), slog.Any("registerTokenRequest", registerTokenRequest))
		http.Error(w, "Error getting floor", http.StatusUnprocessableEntity)
		return
	}
	var found bool
	var roomIndex int
	for i, room := range floor.Rooms {
		if room.Resident.ID == registerTokenRequest.UserID {
			floor.Rooms[i].Resident.ExpoPushToken = registerTokenRequest.ExpoPushToken
			roomIndex = i
			found = true
			break
		}
	}
	if !found {
		logger.Logger.Error("registerTokenRequest", slog.Any("error", "User not found in floor"), slog.Any("registerTokenRequest", registerTokenRequest), slog.Any("floor", floor))
		http.Error(w, "User not found in floor", http.StatusUnprocessableEntity)
		return
	}
	floor, err = updateExpoPushToken(floor, roomIndex)
	if err != nil {
		logger.Logger.Error("registerTokenRequest", slog.Any("error", err), slog.Any("registerTokenRequest", registerTokenRequest), slog.Any("floor", floor))
		http.Error(w, "Error updating expo push token in DB", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(floor)
}

func getJwksFromAuthServer() (map[string][]map[string]interface{}, error) {
	httpClient := &http.Client{}

	req, err := http.NewRequest("GET", "http://172.17.0.3:8081/oauth2/jwks", nil)
	if err != nil {
		return nil, fmt.Errorf("Error creating http request: %w", err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Error getting JWKS: %w", err)
	}
	defer func(Body io.ReadCloser) {
		err := Body.Close()
		if err != nil {
			logger.Logger.Error("Error closing body", slog.Any("error", err))
		}
	}(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Error getting JWKS: %w", err)
	}
	var jwks map[string][]map[string]interface{}
	err = json.NewDecoder(resp.Body).Decode(&jwks)
	if err != nil {
		return nil, fmt.Errorf("Error decoding JWKS: %w", err)
	}
	return jwks, nil
}

func initAuthServerPubKey() (*rsa.PublicKey, error) {
	jwks, err := getJwksFromAuthServer()
	if err != nil {
		return nil, fmt.Errorf("Error initing pub key, getting JWKS failed: %w", err)
	}

	var pubKey *rsa.PublicKey
	for _, key := range jwks["keys"] {
		modulus := key["n"].(string)
		exponent := key["e"].(string)
		n, err := base64.RawURLEncoding.DecodeString(modulus)
		if err != nil {
			logger.Logger.Error("Error decoding modulus", slog.Any("error", err))
			return nil, fmt.Errorf("Error initing pub key, extract public key failed: %w", err)
		}
		e, err := base64.RawURLEncoding.DecodeString(exponent)
		if err != nil {
			logger.Logger.Error("Error decoding exponent", slog.Any("error", err))
			return nil, fmt.Errorf("Error initing pub key, error decoding exponent: %w", err)
		}
		pubKey = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		break
	}

	if pubKey == nil {
		return nil, fmt.Errorf("public key not found")
	}
	return pubKey, nil
}

func loadPublicKey(pemEncodedKey string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(pemEncodedKey))
	if block == nil {
		return nil, errors.New("failed to decode PEM-encoded public key")
	}
	key, _ := x509.ParsePKCS1PublicKey(block.Bytes)
	return key, nil
}
