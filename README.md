<<<<<<< HEAD
Miniactividad: Arquitectura de Microservicios con APIs Multilenguaje, SQLite y Docker

 # 1. Construir y levantar los 4 servicios
docker compose up -d --build

# 2. Ver estado y logs
docker compose ps
docker compose logs -f

# 3. Probar endpoints básicos
curl -X POST http://localhost:8000/users -H "Content-Type: application/json" \
  -d '{"name":"Ana","email":"ana@test.com","password":"secret"}'
curl http://localhost:8000/users

curl http://localhost:8001/health
curl -X POST http://localhost:8001/auth/login -H "Content-Type: application/json" \
  -d '{"email":"admin@test.com","password":"1234"}'

curl -X POST http://localhost:8002/orders -H "Content-Type: application/json" \
  -d '{"customer":"Ana","total":45.5,"status":"CREATED"}'
curl http://localhost:8002/orders

curl -X POST http://localhost:8003/products -H "Content-Type: application/json" \
  -d '{"name":"Teclado","price":29.99,"description":"USB","stock":10}'
curl http://localhost:8003/products

# 4. Recrear contenedores y comprobar persistencia (sin -v en down)
docker compose down
docker compose up -d
curl http://localhost:8000/users
=======
# Microservicios: ejecución local y despliegue en AWS

Las cuatro APIs conservan SQLite para desarrollo local. En AWS, `DB_BACKEND=dynamodb` las conecta a cuatro tablas DynamoDB independientes mediante el rol IAM asignado a cada tarea ECS; no se guardan claves de AWS en el código ni en las imágenes.

| API | Lenguaje | Puerto | Tabla AWS |
|---|---|---:|---|
| Users | Python | 8000 | `microservicios-users-table` |
| Auth | Java | 8001 | `microservicios-auth-table` |
| Orders | Go | 8002 | `microservicios-orders-table` |
| Products | JavaScript | 8003 | `microservicios-products-table` |

## Ejecutar localmente

Desde la raíz, con Docker Desktop iniciado:

```powershell
docker compose up --build -d
docker compose ps
docker compose logs -f
```

SQLite se selecciona por defecto y cada API mantiene su volumen independiente. Para detener:

```powershell
docker compose down
```

Los volúmenes sobreviven a `down`; para borrarlos deliberadamente, usa `docker compose down -v`.

Endpoints locales:

- Users: `http://localhost:8000/users`
- Auth: `http://localhost:8001/health` y `POST http://localhost:8001/auth/login`
- Orders: `http://localhost:8002/orders`
- Products: `http://localhost:8003/products`

Operaciones CRUD:

| API | Crear/listar | Consultar/actualizar/eliminar |
|---|---|---|
| Users | `GET` / `POST /users` | `GET` / `PUT` / `DELETE /users/{id}` |
| Orders | `GET` / `POST /orders` | `GET` / `PUT` o `PATCH` / `DELETE /orders/{id}` |
| Products | `GET` / `POST /products` | `GET` / `PUT` / `DELETE /products/{id}` |
| Auth | `POST /auth/login` | `GET /health` |

Auth conserva, solo para el modo SQLite local, el usuario inicial `admin@test.com` con contraseña `1234`. Puedes sustituirlo estableciendo `AUTH_BOOTSTRAP_EMAIL` y `AUTH_BOOTSTRAP_PASSWORD` en el entorno antes de iniciar Compose.

## Desplegar en AWS (Windows PowerShell)

La infraestructura se crea en dos fases con CloudFormation: primero red, ECR, DynamoDB, logs y roles IAM; después de publicar las imágenes, las definiciones de tareas y servicios Fargate. Los templates están en [`aws/infrastructure.yml`](./aws/infrastructure.yml) y [`aws/services.yml`](./aws/services.yml).

### 1. Pasos en la consola de AWS

1. Inicia sesión en tu cuenta o laboratorio educativo, selecciona **una región** (por ejemplo `us-east-1`) y revisa **Billing and Cost Management**. Si puedes, crea un presupuesto/alerta de gasto.
2. No uses la cuenta root para desplegar. Usa el rol proporcionado por tu curso o una identidad IAM Identity Center con permisos para CloudFormation, IAM/`iam:PassRole`, ECR, ECS, EC2/VPC, DynamoDB, CloudWatch Logs y Secrets Manager.
3. No crees manualmente el secreto de Auth: el template lo generará en **Secrets Manager**, con contraseña aleatoria. La cuenta inicial será `admin@example.com`.
4. Calcula tu IP pública y usa `TU_IP/32` como CIDR permitido para los cuatro puertos. El ejemplo CLI más abajo lo calcula automáticamente; si estás detrás de una VPN, usa la IP de salida correcta.
5. El resto de los recursos se crea con los templates usando AWS CLI. Luego verifica en la consola **CloudFormation**, **ECS**, **ECR**, **DynamoDB**, **Secrets Manager** y **CloudWatch Logs**.

### 2. Preparar AWS CLI y Docker

Instala el [AWS CLI v2 oficial para Windows](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html) (el comando `aws --version` debe mostrar `aws-cli/2.x`) y Docker Desktop. Usa el perfil o método de acceso autorizado por tu curso; no uses la cuenta root:

Si `aws --version` muestra un error de sintaxis de Python, el comando está encontrando un paquete Python llamado `aws` en vez del AWS CLI oficial; instala el MSI de AWS CLI v2 y abre una terminal nueva.

```powershell
aws sts get-caller-identity
docker version
```

Si tu cuenta usa SSO, configura ese perfil con `aws configure sso --profile microservicios`, inicia sesión con `aws sso login --profile microservicios` y selecciona `$env:AWS_PROFILE = "microservicios"`. Configura variables en la misma terminal:

```powershell
$Region = "us-east-1"
$Project = "microservicios"
$InfraStack = "$Project-infra"
$ServicesStack = "$Project-services"
$AllowedCIDR = "$( (Invoke-RestMethod https://checkip.amazonaws.com).Trim() )/32"
$AccountId = aws sts get-caller-identity --query Account --output text
if ($LASTEXITCODE -ne 0) { throw "No se pudo identificar la cuenta AWS." }
$Registry = "$AccountId.dkr.ecr.$Region.amazonaws.com"
```

Confirma que `$AllowedCIDR` corresponde a tu IP de salida. El secreto de Auth se genera en la región seleccionada.

### 3. Crear la infraestructura base

Desde la raíz del proyecto:

```powershell
aws cloudformation deploy `
  --template-file .\aws\infrastructure.yml `
  --stack-name $InfraStack `
  --capabilities CAPABILITY_IAM `
  --parameter-overrides "ProjectName=$Project" "AllowedCIDR=$AllowedCIDR" `
  --region $Region
if ($LASTEXITCODE -ne 0) { throw "Falló la creación de la infraestructura." }
```

Esto crea las cuatro tablas DynamoDB, los cuatro repositorios ECR, un clúster ECS, una VPC con dos subredes públicas, grupos de seguridad, roles separados (cada API solo puede acceder a su tabla), roles de ejecución y grupos de logs.

### 4. Construir y subir las cuatro imágenes a ECR

```powershell
aws ecr get-login-password --region $Region |
  docker login --username AWS --password-stdin $Registry
if ($LASTEXITCODE -ne 0) { throw "Falló la autenticación en ECR." }

$Images = @{
  "users-api" = ".\users-api"
  "auth-api" = ".\auth-api"
  "orders-api" = ".\orders-api"
  "products-api" = ".\products-api"
}
foreach ($Name in $Images.Keys) {
  $Image = "${Registry}/${Project}/${Name}:latest"
  docker buildx build --platform linux/amd64 --tag $Image --push $Images[$Name]
  if ($LASTEXITCODE -ne 0) { throw "Falló la compilación o publicación de $Name." }
}
```

### 5. Crear los servicios Fargate

```powershell
aws cloudformation deploy `
  --template-file .\aws\services.yml `
  --stack-name $ServicesStack `
  --parameter-overrides `
    "ProjectName=$Project" `
    "UsersImage=${Registry}/${Project}/users-api:latest" `
    "AuthImage=${Registry}/${Project}/auth-api:latest" `
    "OrdersImage=${Registry}/${Project}/orders-api:latest" `
    "ProductsImage=${Registry}/${Project}/products-api:latest" `
  --region $Region
if ($LASTEXITCODE -ne 0) { throw "Falló la creación de los servicios ECS." }

aws ecs wait services-stable `
  --cluster "$Project-cluster" `
  --services "$Project-users-api" "$Project-auth-api" "$Project-orders-api" "$Project-products-api" `
  --region $Region
if ($LASTEXITCODE -ne 0) { throw "Los servicios no llegaron al estado estable; revisa ECS y CloudWatch Logs." }
```

### 6. Obtener IPs, probar APIs y consultar logs

Las tareas reciben IP pública dinámica; vuelve a consultar sus IPs después de un reemplazo o nuevo despliegue:

```powershell
$Services = @("users-api", "auth-api", "orders-api", "products-api")
$PublicIps = @{}
foreach ($Name in $Services) {
  $TaskArn = aws ecs list-tasks `
    --cluster "$Project-cluster" `
    --service-name "$Project-$Name" `
    --query "taskArns[0]" --output text --region $Region
  $Eni = aws ecs describe-tasks `
    --cluster "$Project-cluster" --tasks $TaskArn `
    --query "tasks[0].attachments[0].details[?name=='networkInterfaceId'].value | [0]" `
    --output text --region $Region
  $PublicIp = aws ec2 describe-network-interfaces `
    --network-interface-ids $Eni `
    --query "NetworkInterfaces[0].Association.PublicIp" --output text --region $Region
  $PublicIps[$Name] = $PublicIp
  "${Name}: $PublicIp"
}
```

Prueba los endpoints; el script anterior deja las IPs en `$PublicIps`:

```powershell
Invoke-RestMethod "http://$($PublicIps['users-api']):8000/users"
Invoke-RestMethod "http://$($PublicIps['auth-api']):8001/health"
Invoke-RestMethod "http://$($PublicIps['orders-api']):8002/orders"
Invoke-RestMethod "http://$($PublicIps['products-api']):8003/products"
```

Para registrar y consultar datos, usa los mismos métodos y rutas CRUD descritos para la ejecución local; por ejemplo:

```powershell
Invoke-RestMethod -Method Post `
  -Uri "http://$($PublicIps['users-api']):8000/users" `
  -ContentType "application/json" `
  -Body '{"name":"Ana","email":"ana@example.com","password":"cambia-esta-clave"}'

aws logs tail "/ecs/$Project/users-api" --since 10m --region $Region
```

Auth recibe el usuario desde Secrets Manager. Recupera el secreto en memoria (no lo imprimas ni lo guardes en el repositorio) y prueba el login:

```powershell
$AuthCredentials = aws secretsmanager get-secret-value `
  --secret-id "$Project/auth-bootstrap" `
  --query SecretString --output text --region $Region | ConvertFrom-Json
$LoginBody = @{ email = $AuthCredentials.email; password = $AuthCredentials.password } | ConvertTo-Json
Invoke-RestMethod -Method Post `
  -Uri "http://$($PublicIps['auth-api']):8001/auth/login" `
  -ContentType "application/json" -Body $LoginBody
```

Comprueba los registros en los grupos `/ecs/microservicios/users-api`, `/ecs/microservicios/auth-api`, `/ecs/microservicios/orders-api` y `/ecs/microservicios/products-api`.

### 7. Eliminar recursos para evitar costos

Elimina primero los servicios/tareas y luego la infraestructura. Esto también elimina las tablas con sus datos y vacía los repositorios ECR:

```powershell
aws cloudformation delete-stack --stack-name $ServicesStack --region $Region
aws cloudformation wait stack-delete-complete --stack-name $ServicesStack --region $Region
aws cloudformation delete-stack --stack-name $InfraStack --region $Region
aws cloudformation wait stack-delete-complete --stack-name $InfraStack --region $Region
```

El secreto se conserva al borrar el stack para que puedas decidir explícitamente cuándo eliminarlo. Bórralo solo si confirmas que es el secreto de esta práctica:

```powershell
$AuthSecretArn = aws secretsmanager describe-secret `
  --secret-id "$Project/auth-bootstrap" `
  --query ARN --output text --region $Region
aws secretsmanager delete-secret `
  --secret-id $AuthSecretArn `
  --force-delete-without-recovery `
  --region $Region
```

Esta configuración expone los puertos HTTP directamente en IPs públicas para la demostración. Mantén `AllowedCIDR` limitado a tu IP; no es una configuración de producción (no incluye dominio, HTTPS ni balanceador).
>>>>>>> 4992621 (microservicios a aws)
