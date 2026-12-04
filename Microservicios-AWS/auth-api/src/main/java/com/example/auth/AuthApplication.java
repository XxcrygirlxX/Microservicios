package com.example.auth;

import jakarta.annotation.PostConstruct;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.http.HttpStatus;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.*;
import software.amazon.awssdk.auth.credentials.DefaultCredentialsProvider;
import software.amazon.awssdk.regions.Region;
import software.amazon.awssdk.services.dynamodb.DynamoDbClient;
import software.amazon.awssdk.services.dynamodb.model.AttributeValue;
import software.amazon.awssdk.services.dynamodb.model.ConditionalCheckFailedException;
import software.amazon.awssdk.services.dynamodb.model.GetItemRequest;
import software.amazon.awssdk.services.dynamodb.model.PutItemRequest;

import java.io.File;
import java.sql.*;
import java.time.Instant;
import java.util.HashMap;
import java.util.Map;
import java.util.UUID;

@SpringBootApplication
@RestController
public class AuthApplication {

    private static final String DB_BACKEND = System.getenv().getOrDefault("DB_BACKEND", "sqlite");
    private static final String DB_PATH = System.getenv().getOrDefault("DB_PATH", "/data/auth.db");
    private static final String JDBC_URL = "jdbc:sqlite:" + DB_PATH;
    private static final String TABLE_NAME = System.getenv().getOrDefault("DYNAMODB_TABLE", "auth-table");
    private final DynamoDbClient dynamoDb = "dynamodb".equalsIgnoreCase(DB_BACKEND)
            ? DynamoDbClient.builder()
                    .region(Region.of(System.getenv().getOrDefault("AWS_REGION", "us-east-1")))
                    .credentialsProvider(DefaultCredentialsProvider.create())
                    .build()
            : null;

    public static void main(String[] args) {
        SpringApplication.run(AuthApplication.class, args);
    }

    @PostConstruct
    public void initDb() throws Exception {
        if ("dynamodb".equalsIgnoreCase(DB_BACKEND)) {
            seedBootstrapCredential(
                    System.getenv().getOrDefault("AUTH_BOOTSTRAP_EMAIL", ""),
                    System.getenv().getOrDefault("AUTH_BOOTSTRAP_PASSWORD", ""));
            return;
        }
        if (!"sqlite".equalsIgnoreCase(DB_BACKEND)) {
            throw new IllegalStateException("DB_BACKEND no soportado: " + DB_BACKEND);
        }
        File dbFile = new File(DB_PATH);
        if (dbFile.getParentFile() != null) {
            dbFile.getParentFile().mkdirs();
        }
        try (Connection conn = DriverManager.getConnection(JDBC_URL);
             Statement st = conn.createStatement()) {
            st.execute("""
                CREATE TABLE IF NOT EXISTS credentials (
                    email TEXT PRIMARY KEY,
                    password TEXT NOT NULL
                )
                """);
            st.execute("""
                CREATE TABLE IF NOT EXISTS auth_logs (
                    id INTEGER PRIMARY KEY AUTOINCREMENT,
                    email TEXT NOT NULL,
                    valid INTEGER NOT NULL,
                    timestamp TEXT NOT NULL
                )
                """);
        }
        String bootstrapEmail = System.getenv().getOrDefault("AUTH_BOOTSTRAP_EMAIL", "admin@test.com");
        String bootstrapPassword = System.getenv().getOrDefault("AUTH_BOOTSTRAP_PASSWORD", "1234");
        try (Connection conn = DriverManager.getConnection(JDBC_URL);
             PreparedStatement ps = conn.prepareStatement(
                     "INSERT OR IGNORE INTO credentials (email, password) VALUES (?, ?)")) {
            ps.setString(1, bootstrapEmail);
            ps.setString(2, bootstrapPassword);
            ps.executeUpdate();
        }
    }

    private void seedBootstrapCredential(String email, String password) {
        if (email.isBlank() || password.isBlank()) {
            return;
        }
        Map<String, AttributeValue> item = new HashMap<>();
        item.put("email", AttributeValue.builder().s(email).build());
        item.put("record_id", AttributeValue.builder().s("CREDENTIAL").build());
        item.put("password", AttributeValue.builder().s(password).build());
        try {
            dynamoDb.putItem(PutItemRequest.builder()
                    .tableName(TABLE_NAME)
                    .item(item)
                    .conditionExpression("attribute_not_exists(record_id)")
                    .build());
        } catch (ConditionalCheckFailedException alreadySeeded) {
            // Credentials are initialized once; task replacements must not overwrite them.
        }
    }

    @GetMapping("/health")
    public Map<String, Object> health() {
        return Map.of("service", "auth-api", "status", "UP");
    }

    @PostMapping("/auth/login")
    public ResponseEntity<Map<String, Object>> login(@RequestBody Map<String, String> body) throws Exception {
        String email = body.getOrDefault("email", "");
        String password = body.getOrDefault("password", "");
        boolean isValid;
        if ("dynamodb".equalsIgnoreCase(DB_BACKEND)) {
            isValid = false;
            if (!email.isBlank() && !password.isBlank()) {
                Map<String, AttributeValue> key = Map.of(
                        "email", AttributeValue.builder().s(email).build(),
                        "record_id", AttributeValue.builder().s("CREDENTIAL").build());
                Map<String, AttributeValue> item = dynamoDb.getItem(GetItemRequest.builder()
                        .tableName(TABLE_NAME)
                        .key(key)
                        .consistentRead(true)
                        .build()).item();
                isValid = item.containsKey("password")
                        && item.get("password").s().equals(password);
            }
        } else {
            isValid = false;
            try (Connection conn = DriverManager.getConnection(JDBC_URL);
                 PreparedStatement ps = conn.prepareStatement(
                         "SELECT 1 FROM credentials WHERE email = ? AND password = ?")) {
                ps.setString(1, email);
                ps.setString(2, password);
                try (ResultSet rs = ps.executeQuery()) {
                    isValid = rs.next();
                }
            }
        }

        String timestamp = Instant.now().toString();
        if ("dynamodb".equalsIgnoreCase(DB_BACKEND)) {
            Map<String, AttributeValue> log = new HashMap<>();
            log.put("email", AttributeValue.builder()
                    .s(email.isBlank() ? "(empty)" : email).build());
            log.put("record_id", AttributeValue.builder()
                    .s("LOG#" + timestamp + "#" + UUID.randomUUID()).build());
            log.put("valid", AttributeValue.builder().bool(isValid).build());
            log.put("timestamp", AttributeValue.builder().s(timestamp).build());
            dynamoDb.putItem(PutItemRequest.builder().tableName(TABLE_NAME).item(log).build());
        } else {
            try (Connection conn = DriverManager.getConnection(JDBC_URL);
                 PreparedStatement logPs = conn.prepareStatement(
                         "INSERT INTO auth_logs (email, valid, timestamp) VALUES (?, ?, ?)")) {
                logPs.setString(1, email);
                logPs.setInt(2, isValid ? 1 : 0);
                logPs.setString(3, timestamp);
                logPs.executeUpdate();
            }
        }

        if (isValid) {
            return ResponseEntity.ok(Map.of(
                    "valid", true,
                    "message", "Credenciales validas",
                    "email", email
            ));
        }
        return ResponseEntity.status(HttpStatus.UNAUTHORIZED).body(Map.of(
                "valid", false,
                "message", "Credenciales invalidas"
        ));
    }
}