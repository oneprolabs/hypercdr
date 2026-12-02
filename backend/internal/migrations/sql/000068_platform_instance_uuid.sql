alter table platform_settings alter column platform_instance_id set default gen_random_uuid()::text;
