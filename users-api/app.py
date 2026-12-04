import os
import sqlite3
from decimal import Decimal

import boto3
from boto3.dynamodb.conditions import Key
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel

DB_BACKEND = os.getenv("DB_BACKEND", "sqlite").lower()
DB_PATH = os.getenv("DB_PATH", "/data/users.db")
TABLE_NAME = os.getenv("DYNAMODB_TABLE", "users-table")
if DB_BACKEND == "sqlite":
    os.makedirs(os.path.dirname(DB_PATH), exist_ok=True)
elif DB_BACKEND == "dynamodb":
    dynamodb = boto3.resource("dynamodb")
    table = dynamodb.Table(TABLE_NAME)
else:
    raise ValueError(f"DB_BACKEND no soportado: {DB_BACKEND}")

app = FastAPI(title="Users API")


def get_conn():
    conn = sqlite3.connect(DB_PATH)
    conn.row_factory = sqlite3.Row
    return conn


@app.on_event("startup")
def init_db():
    if DB_BACKEND == "dynamodb":
        return
    with get_conn() as conn:
        conn.execute(
            """
            CREATE TABLE IF NOT EXISTS users (
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                name TEXT NOT NULL,
                email TEXT NOT NULL UNIQUE,
                password TEXT NOT NULL
            )
            """
        )


class UserIn(BaseModel):
    name: str
    email: str
    password: str


def next_user_id():
    response = table.update_item(
        Key={"id": 0},
        UpdateExpression="ADD #counter :one",
        ExpressionAttributeNames={"#counter": "counter"},
        ExpressionAttributeValues={":one": Decimal(1)},
        ReturnValues="UPDATED_NEW",
    )
    return int(response["Attributes"]["counter"])


def find_by_email(email, exclude_id=None):
    response = table.query(
        IndexName="email-index",
        KeyConditionExpression=Key("email").eq(email),
    )
    matches = response["Items"]
    while response.get("LastEvaluatedKey"):
        response = table.query(
            IndexName="email-index",
            KeyConditionExpression=Key("email").eq(email),
            ExclusiveStartKey=response["LastEvaluatedKey"],
        )
        matches.extend(response["Items"])
    return any(user["id"] != exclude_id for user in matches)


@app.post("/users", status_code=201)
def create_user(user: UserIn):
    if DB_BACKEND == "dynamodb":
        if find_by_email(user.email):
            raise HTTPException(status_code=400, detail="Email ya registrado")
        user_id = next_user_id()
        item = {
            "id": user_id,
            "name": user.name,
            "email": user.email,
            "password": user.password,
        }
        table.put_item(Item=item)
        return {key: item[key] for key in ("id", "name", "email")}
    with get_conn() as conn:
        try:
            cur = conn.execute(
                "INSERT INTO users (name, email, password) VALUES (?, ?, ?)",
                (user.name, user.email, user.password),
            )
            conn.commit()
            row = conn.execute(
                "SELECT id, name, email FROM users WHERE id = ?", (cur.lastrowid,)
            ).fetchone()
            return dict(row)
        except sqlite3.IntegrityError:
            raise HTTPException(status_code=400, detail="Email ya registrado")


@app.get("/users")
def list_users():
    if DB_BACKEND == "dynamodb":
        items = []
        response = table.scan()
        items.extend(response["Items"])
        while response.get("LastEvaluatedKey"):
            response = table.scan(ExclusiveStartKey=response["LastEvaluatedKey"])
            items.extend(response["Items"])
        return [
            {key: user[key] for key in ("id", "name", "email")}
            for user in items
            if user.get("id") != 0
        ]
    with get_conn() as conn:
        rows = conn.execute("SELECT id, name, email FROM users").fetchall()
        return [dict(r) for r in rows]


@app.get("/users/{user_id}")
def get_user(user_id: int):
    if DB_BACKEND == "dynamodb":
        response = table.get_item(Key={"id": user_id})
        user = response.get("Item")
        if not user or user_id == 0:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        return {key: user[key] for key in ("id", "name", "email")}
    with get_conn() as conn:
        row = conn.execute(
            "SELECT id, name, email FROM users WHERE id = ?", (user_id,)
        ).fetchone()
        if not row:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        return dict(row)


@app.put("/users/{user_id}")
def update_user(user_id: int, user: UserIn):
    if DB_BACKEND == "dynamodb":
        if user_id == 0:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        existing = table.get_item(Key={"id": user_id}).get("Item")
        if not existing:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        if find_by_email(user.email, exclude_id=user_id):
            raise HTTPException(status_code=400, detail="Email ya registrado")
        item = {
            "id": user_id,
            "name": user.name,
            "email": user.email,
            "password": user.password,
        }
        table.put_item(Item=item)
        return {key: item[key] for key in ("id", "name", "email")}
    with get_conn() as conn:
        cur = conn.execute(
            "UPDATE users SET name = ?, email = ?, password = ? WHERE id = ?",
            (user.name, user.email, user.password, user_id),
        )
        conn.commit()
        if cur.rowcount == 0:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        row = conn.execute(
            "SELECT id, name, email FROM users WHERE id = ?", (user_id,)
        ).fetchone()
        return dict(row)


@app.delete("/users/{user_id}")
def delete_user(user_id: int):
    if DB_BACKEND == "dynamodb":
        if user_id == 0:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        response = table.delete_item(
            Key={"id": user_id}, ReturnValues="ALL_OLD"
        )
        if not response.get("Attributes"):
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        return {"deleted": True, "id": user_id}
    with get_conn() as conn:
        cur = conn.execute("DELETE FROM users WHERE id = ?", (user_id,))
        conn.commit()
        if cur.rowcount == 0:
            raise HTTPException(status_code=404, detail="Usuario no encontrado")
        return {"deleted": True, "id": user_id}