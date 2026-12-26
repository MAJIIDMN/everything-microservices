-- 0011 filled these tables in one go. PostgreSQL collects their statistics by itself, but only looks for work once a
-- minute, and until then a recommendation reads all purchases. See docs/adr/0030.
ANALYZE recommendations.courses, recommendations.purchases;
