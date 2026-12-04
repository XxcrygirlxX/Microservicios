const fs = require("fs");
const path = require("path");
const express = require("express");
const Database = require("better-sqlite3");
const {
  DynamoDBClient,
} = require("@aws-sdk/client-dynamodb");
const {
  DeleteCommand,
  DynamoDBDocumentClient,
  GetCommand,
  PutCommand,
  ScanCommand,
  UpdateCommand,
} = require("@aws-sdk/lib-dynamodb");

const dbBackend = (process.env.DB_BACKEND || "sqlite").toLowerCase();
const tableName = process.env.DYNAMODB_TABLE || "products-table";
let db;
let dynamodb;

if (dbBackend === "sqlite") {
  const dbPath = process.env.DB_PATH || "/data/products.db";
  fs.mkdirSync(path.dirname(dbPath), { recursive: true });
  db = new Database(dbPath);
  db.exec(`
    CREATE TABLE IF NOT EXISTS products (
      id INTEGER PRIMARY KEY AUTOINCREMENT,
      name TEXT NOT NULL,
      price REAL NOT NULL,
      description TEXT,
      stock INTEGER NOT NULL DEFAULT 0
    )
  `);
} else if (dbBackend === "dynamodb") {
  dynamodb = DynamoDBDocumentClient.from(new DynamoDBClient({}));
} else {
  throw new Error(`DB_BACKEND no soportado: ${dbBackend}`);
}

async function nextProductId() {
  const result = await dynamodb.send(new UpdateCommand({
    TableName: tableName,
    Key: { id: 0 },
    UpdateExpression: "ADD #counter :one",
    ExpressionAttributeNames: { "#counter": "counter" },
    ExpressionAttributeValues: { ":one": 1 },
    ReturnValues: "UPDATED_NEW",
  }));
  return result.Attributes.counter;
}

async function scanAllProducts() {
  const products = [];
  let ExclusiveStartKey;
  do {
    const result = await dynamodb.send(new ScanCommand({
      TableName: tableName,
      ExclusiveStartKey,
    }));
    products.push(...(result.Items || []).filter((item) => item.id !== 0));
    ExclusiveStartKey = result.LastEvaluatedKey;
  } while (ExclusiveStartKey);
  return products;
}

const app = express();
app.use(express.json());

app.post("/products", async (req, res, next) => {
  try {
    const { name, price, description = "", stock = 0 } = req.body;
    if (!name || price === undefined) {
      return res.status(400).json({ error: "name y price son obligatorios" });
    }

    if (dbBackend === "dynamodb") {
      const product = {
        id: await nextProductId(),
        name,
        price,
        description,
        stock,
      };
      await dynamodb.send(new PutCommand({ TableName: tableName, Item: product }));
      return res.status(201).json(product);
    }

    const info = db
      .prepare("INSERT INTO products (name, price, description, stock) VALUES (?, ?, ?, ?)")
      .run(name, price, description, stock);
    const product = db.prepare("SELECT * FROM products WHERE id = ?").get(info.lastInsertRowid);
    return res.status(201).json(product);
  } catch (error) {
    return next(error);
  }
});

app.get("/products", async (_req, res, next) => {
  try {
    if (dbBackend === "dynamodb") {
      return res.json(await scanAllProducts());
    }
    return res.json(db.prepare("SELECT * FROM products").all());
  } catch (error) {
    return next(error);
  }
});

app.get("/products/:id", async (req, res, next) => {
  try {
    const id = Number(req.params.id);
    const product = dbBackend === "dynamodb"
      ? (await dynamodb.send(new GetCommand({ TableName: tableName, Key: { id } }))).Item
      : db.prepare("SELECT * FROM products WHERE id = ?").get(req.params.id);
    if (!product || id === 0) {
      return res.status(404).json({ error: "Producto no encontrado" });
    }
    return res.json(product);
  } catch (error) {
    return next(error);
  }
});

app.put("/products/:id", async (req, res, next) => {
  try {
    const id = Number(req.params.id);
    const { name, price, description = "", stock = 0 } = req.body;
    if (dbBackend === "dynamodb") {
      const existing = (await dynamodb.send(new GetCommand({
        TableName: tableName,
        Key: { id },
      }))).Item;
      if (!existing || id === 0) {
        return res.status(404).json({ error: "Producto no encontrado" });
      }
      const product = { id, name, price, description, stock };
      await dynamodb.send(new PutCommand({ TableName: tableName, Item: product }));
      return res.json(product);
    }

    const info = db
      .prepare("UPDATE products SET name = ?, price = ?, description = ?, stock = ? WHERE id = ?")
      .run(name, price, description, stock, req.params.id);
    if (info.changes === 0) {
      return res.status(404).json({ error: "Producto no encontrado" });
    }
    return res.json(db.prepare("SELECT * FROM products WHERE id = ?").get(req.params.id));
  } catch (error) {
    return next(error);
  }
});

app.delete("/products/:id", async (req, res, next) => {
  try {
    const id = Number(req.params.id);
    if (dbBackend === "dynamodb") {
      if (id === 0) {
        return res.status(404).json({ error: "Producto no encontrado" });
      }
      const result = await dynamodb.send(new DeleteCommand({
        TableName: tableName,
        Key: { id },
        ReturnValues: "ALL_OLD",
      }));
      if (!result.Attributes) {
        return res.status(404).json({ error: "Producto no encontrado" });
      }
      return res.json({ deleted: true, id });
    }

    const info = db.prepare("DELETE FROM products WHERE id = ?").run(req.params.id);
    if (info.changes === 0) {
      return res.status(404).json({ error: "Producto no encontrado" });
    }
    return res.json({ deleted: true, id });
  } catch (error) {
    return next(error);
  }
});

app.use((error, _req, res, _next) => {
  console.error(error);
  res.status(500).json({ error: "Error interno del servidor" });
});

app.listen(8003, "0.0.0.0", () => {
  console.log("Products API running on port 8003");
});
