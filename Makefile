.PHONY: up-seed up down down-clean

# Run Docker Compose up (PostgreSQL, Redis, Mailpit, migrations, API) and seed the database
up-seed:
	docker compose up -d --build
	docker compose exec api /app/seed

# Run Docker Compose up without database seed
up:
	docker compose up -d --build

# Stop and remove containers
down:
	docker compose down

# Stop containers and remove volumes
down-clean:
	docker compose down -v
