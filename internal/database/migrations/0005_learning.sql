-- Which lessons a learner completed, and reviews.

CREATE TABLE progress (
    user_id      uuid NOT NULL REFERENCES users (id),
    lesson_id    uuid NOT NULL REFERENCES lessons (id) ON DELETE CASCADE,
    completed_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, lesson_id)
);
-- Used when an instructor deletes a lesson.
CREATE INDEX ix_progress_lesson_id ON progress (lesson_id);

CREATE TABLE reviews (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id),
    course_id  uuid NOT NULL REFERENCES courses (id),
    rating     smallint NOT NULL,
    body       text NOT NULL,
    created_at timestamptz NOT NULL,
    CONSTRAINT uq_reviews_user_id_course_id UNIQUE (user_id, course_id),
    CONSTRAINT ck_reviews_rating CHECK (rating BETWEEN 1 AND 5)
);
CREATE INDEX ix_reviews_course_id_id ON reviews (course_id, id);
