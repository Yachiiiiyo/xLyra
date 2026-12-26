-- +goose Up
ALTER TABLE route_groups DROP CONSTRAINT route_groups_strategy_check;
ALTER TABLE route_groups ADD CONSTRAINT route_groups_strategy_check CHECK (strategy IN ('ordered', 'weighted', 'cheapest', 'fastest', 'smart'));

-- +goose Down
UPDATE route_groups SET strategy = 'weighted' WHERE strategy IN ('fastest', 'smart');
ALTER TABLE route_groups DROP CONSTRAINT route_groups_strategy_check;
ALTER TABLE route_groups ADD CONSTRAINT route_groups_strategy_check CHECK (strategy IN ('ordered', 'weighted', 'cheapest'));
