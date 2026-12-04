package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	_ "github.com/mattn/go-sqlite3"
)

type Order struct {
	ID        int64   `json:"id" dynamodbav:"id"`
	Customer  string  `json:"customer" dynamodbav:"customer"`
	Total     float64 `json:"total" dynamodbav:"total"`
	Status    string  `json:"status" dynamodbav:"status"`
	CreatedAt string  `json:"created_at" dynamodbav:"created_at"`
}

var (
	db        *sql.DB
	dynamoDB  *dynamodb.Client
	dbBackend = strings.ToLower(os.Getenv("DB_BACKEND"))
	tableName = os.Getenv("DYNAMODB_TABLE")
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func initDB() error {
	if dbBackend == "" {
		dbBackend = "sqlite"
	}
	if tableName == "" {
		tableName = "orders-table"
	}
	switch dbBackend {
	case "sqlite":
		dbPath := os.Getenv("DB_PATH")
		if dbPath == "" {
			dbPath = "/data/orders.db"
		}
		if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
			return err
		}
		var err error
		db, err = sql.Open("sqlite3", dbPath)
		if err != nil {
			return err
		}
		_, err = db.Exec(`
			CREATE TABLE IF NOT EXISTS orders (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				customer TEXT NOT NULL,
				total REAL NOT NULL,
				status TEXT NOT NULL,
				created_at TEXT NOT NULL
			)
		`)
		return err
	case "dynamodb":
		cfg, err := config.LoadDefaultConfig(context.Background())
		if err != nil {
			return fmt.Errorf("load AWS configuration: %w", err)
		}
		dynamoDB = dynamodb.NewFromConfig(cfg)
		return nil
	default:
		return fmt.Errorf("DB_BACKEND no soportado: %s", dbBackend)
	}
}

func nextOrderID(ctx context.Context) (int64, error) {
	output, err := dynamoDB.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(tableName),
		Key:              map[string]types.AttributeValue{"id": &types.AttributeValueMemberN{Value: "0"}},
		UpdateExpression: aws.String("ADD #counter :one"),
		ExpressionAttributeNames: map[string]string{
			"#counter": "counter",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":one": &types.AttributeValueMemberN{Value: "1"},
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	if err != nil {
		return 0, err
	}
	var counter struct {
		Value int64 `dynamodbav:"counter"`
	}
	if err := attributevalue.UnmarshalMap(output.Attributes, &counter); err != nil {
		return 0, err
	}
	return counter.Value, nil
}

func ordersHandler(w http.ResponseWriter, r *http.Request) {
	if dbBackend == "dynamodb" {
		dynamoOrdersHandler(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := db.Query("SELECT id, customer, total, status, created_at FROM orders")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		defer rows.Close()

		orders := []Order{}
		for rows.Next() {
			var o Order
			if err := rows.Scan(&o.ID, &o.Customer, &o.Total, &o.Status, &o.CreatedAt); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			orders = append(orders, o)
		}
		if err := rows.Err(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, orders)

	case http.MethodPost:
		var req struct {
			Customer string  `json:"customer"`
			Total    float64 `json:"total"`
			Status   string  `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON invalido"})
			return
		}
		if req.Status == "" {
			req.Status = "PENDING"
		}
		now := time.Now().UTC().Format(time.RFC3339)
		res, err := db.Exec(
			"INSERT INTO orders (customer, total, status, created_at) VALUES (?, ?, ?, ?)",
			req.Customer, req.Total, req.Status, now,
		)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		id, err := res.LastInsertId()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, Order{
			ID: id, Customer: req.Customer, Total: req.Total, Status: req.Status, CreatedAt: now,
		})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Metodo no permitido"})
	}
}

func dynamoOrdersHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		orders := []Order{}
		var startKey map[string]types.AttributeValue
		for {
			output, err := dynamoDB.Scan(r.Context(), &dynamodb.ScanInput{
				TableName:         aws.String(tableName),
				ExclusiveStartKey: startKey,
			})
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			page := []Order{}
			if err := attributevalue.UnmarshalListOfMaps(output.Items, &page); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
			for _, order := range page {
				if order.ID != 0 {
					orders = append(orders, order)
				}
			}
			if len(output.LastEvaluatedKey) == 0 {
				break
			}
			startKey = output.LastEvaluatedKey
		}
		writeJSON(w, http.StatusOK, orders)

	case http.MethodPost:
		var order Order
		if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSON invalido"})
			return
		}
		if order.Status == "" {
			order.Status = "PENDING"
		}
		id, err := nextOrderID(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		order.ID = id
		order.CreatedAt = time.Now().UTC().Format(time.RFC3339)
		item, err := attributevalue.MarshalMap(order)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if _, err := dynamoDB.PutItem(r.Context(), &dynamodb.PutItemInput{
			TableName: aws.String(tableName), Item: item,
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, order)

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Metodo no permitido"})
	}
}

func orderByIDHandler(w http.ResponseWriter, r *http.Request) {
	idStr := strings.TrimPrefix(r.URL.Path, "/orders/")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ID invalido"})
		return
	}
	if dbBackend == "dynamodb" {
		dynamoOrderByIDHandler(w, r, id)
		return
	}

	switch r.Method {
	case http.MethodGet:
		var o Order
		err := db.QueryRow(
			"SELECT id, customer, total, status, created_at FROM orders WHERE id = ?", id,
		).Scan(&o.ID, &o.Customer, &o.Total, &o.Status, &o.CreatedAt)
		if err == sql.ErrNoRows {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
			return
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, o)

	case http.MethodPatch, http.MethodPut:
		var req struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Status == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Estado requerido"})
			return
		}
		res, err := db.Exec("UPDATE orders SET status = ? WHERE id = ?", req.Status, id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		rows, err := res.RowsAffected()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if rows == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": req.Status})

	case http.MethodDelete:
		res, err := db.Exec("DELETE FROM orders WHERE id = ?", id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		rows, err := res.RowsAffected()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if rows == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Metodo no permitido"})
	}
}

func dynamoOrderByIDHandler(w http.ResponseWriter, r *http.Request, id int64) {
	key := map[string]types.AttributeValue{"id": &types.AttributeValueMemberN{Value: strconv.FormatInt(id, 10)}}
	switch r.Method {
	case http.MethodGet:
		output, err := dynamoDB.GetItem(r.Context(), &dynamodb.GetItemInput{
			TableName: aws.String(tableName), Key: key,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if len(output.Item) == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
			return
		}
		var order Order
		if err := attributevalue.UnmarshalMap(output.Item, &order); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, order)

	case http.MethodPatch, http.MethodPut:
		var req struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Status == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Estado requerido"})
			return
		}
		_, err := dynamoDB.UpdateItem(r.Context(), &dynamodb.UpdateItemInput{
			TableName:           aws.String(tableName),
			Key:                 key,
			UpdateExpression:    aws.String("SET #status = :status"),
			ConditionExpression: aws.String("attribute_exists(id)"),
			ExpressionAttributeNames: map[string]string{
				"#status": "status",
			},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":status": &types.AttributeValueMemberS{Value: req.Status},
			},
		})
		if err != nil {
			var notFound *types.ConditionalCheckFailedException
			if errors.As(err, &notFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": req.Status})

	case http.MethodDelete:
		output, err := dynamoDB.DeleteItem(r.Context(), &dynamodb.DeleteItemInput{
			TableName:    aws.String(tableName),
			Key:          key,
			ReturnValues: types.ReturnValueAllOld,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if len(output.Attributes) == 0 {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Pedido no encontrado"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Metodo no permitido"})
	}
}

func main() {
	if err := initDB(); err != nil {
		log.Fatal(err)
	}
	if db != nil {
		defer db.Close()
	}

	http.HandleFunc("/orders", ordersHandler)
	http.HandleFunc("/orders/", orderByIDHandler)
	log.Fatal(http.ListenAndServe(":8002", nil))
}
