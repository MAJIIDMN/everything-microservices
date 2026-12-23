from concurrent.futures import ThreadPoolExecutor
from typing import Any

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from tests.api.helpers import bearer, register
from tests.conftest import new_client

pytestmark = pytest.mark.pg

DRAFT: dict[str, Any] = {
    "title": "Python: the Basics",
    "summary": "First steps",
    "description": "All about **Python**",
    "category": "programming",
    "level": "beginner",
    "price_minor": 4900,
    "lessons": [
        {"title": "One", "body": "Text one", "duration_s": 60},
        {"title": "Two", "body": "Text two", "duration_s": 90},
    ],
}
COURSES = "/v1/instructor/courses"


@pytest.fixture
def grace(client: TestClient) -> TestClient:
    """A signed-in instructor."""
    return instructor(client, "grace@example.com")


def instructor(client: TestClient, email: str) -> TestClient:
    client.headers.update(bearer(register(client, email, role="instructor")))
    return client


def draft(client: TestClient, **changes: Any) -> dict[str, Any]:
    response = client.post(COURSES, json={**DRAFT, **changes})
    assert response.status_code == 201, response.text
    course: dict[str, Any] = response.json()
    return course


def update_body(course: dict[str, Any], **changes: Any) -> dict[str, Any]:
    fields = ("title", "summary", "description", "category", "level", "lessons", "version")
    body = {name: course[name] for name in fields}
    return {**body, "price_minor": course["price"]["amount_minor"], **changes}


def outcome(response: Any) -> tuple[int, str]:
    return response.status_code, response.json()["code"]


def test_a_draft_keeps_what_was_sent(grace: TestClient) -> None:
    course = draft(grace)
    assert (course["status"], course["version"], course["sales"]) == ("draft", 1, 0)
    assert course["slug"].startswith("python-the-basics-")
    assert course["price"] == {"amount_minor": 4900, "currency": "USD"}
    assert [(x["title"], x["body"]) for x in course["lessons"]] == [
        ("One", "Text one"),
        ("Two", "Text two"),
    ]
    assert grace.get(f"{COURSES}/{course['id']}").json() == course


def test_two_courses_may_share_a_title(grace: TestClient) -> None:
    assert draft(grace)["slug"] != draft(grace)["slug"]
    assert draft(grace, title="日本語")["slug"].startswith("course-")


def test_a_draft_is_public_after_publishing(client: TestClient, app: FastAPI) -> None:
    grace = instructor(client, "grace@example.com")
    guest = new_client(app)
    course = draft(grace)
    page = f"/v1/courses/{course['slug']}"
    assert guest.get(page).status_code == 404

    published = grace.post(f"{COURSES}/{course['id']}/publish")
    assert (published.status_code, published.json()["status"]) == (200, "published")
    assert guest.get(page).json()["title"] == DRAFT["title"]
    # Publishing again changes nothing.
    assert grace.post(f"{COURSES}/{course['id']}/publish").json() == published.json()

    withdrawn = grace.post(f"{COURSES}/{course['id']}/withdraw")
    assert (withdrawn.status_code, withdrawn.json()["status"]) == (200, "withdrawn")
    assert guest.get(page).status_code == 404
    assert grace.post(f"{COURSES}/{course['id']}/withdraw").json() == withdrawn.json()


def test_publishing_lists_what_is_missing(grace: TestClient) -> None:
    course = draft(grace, lessons=[], price_minor=0)
    response = grace.post(f"{COURSES}/{course['id']}/publish")
    assert outcome(response) == (409, "course_not_publishable")
    assert response.json()["errors"] == [
        {"field": "lessons", "code": "required"},
        {"field": "price_minor", "code": "required"},
    ]


def test_status_changes_that_make_no_sense(grace: TestClient) -> None:
    course = draft(grace)
    url = f"{COURSES}/{course['id']}"
    assert outcome(grace.post(f"{url}/withdraw")) == (409, "course_not_published")
    grace.post(f"{url}/publish")
    grace.post(f"{url}/withdraw")
    assert outcome(grace.post(f"{url}/publish")) == (409, "course_not_publishable")


def test_an_update_replaces_the_content(grace: TestClient) -> None:
    course = draft(grace)
    one, two = course["lessons"]
    lessons = [two, {"title": "New", "body": "New text", "duration_s": 5}, {**one, "title": "1st"}]
    body = update_body(course, title="Python 2", category="design", lessons=lessons)
    updated = grace.put(f"{COURSES}/{course['id']}", json=body)
    assert updated.status_code == 200, updated.text
    result = updated.json()
    assert (result["title"], result["category"], result["version"]) == ("Python 2", "design", 2)
    assert result["slug"] == course["slug"]
    assert [x["title"] for x in result["lessons"]] == ["Two", "New", "1st"]
    assert (result["lessons"][0], result["lessons"][2]["id"]) == (two, one["id"])
    assert grace.get(f"{COURSES}/{course['id']}").json() == result

    body = update_body(result, lessons=[one])
    assert grace.put(f"{COURSES}/{course['id']}", json=body).json()["lessons"] == [one]


def test_a_stale_version_conflicts(grace: TestClient) -> None:
    course = draft(grace)
    url = f"{COURSES}/{course['id']}"
    assert grace.put(url, json=update_body(course, title="First")).status_code == 200
    second = grace.put(url, json=update_body(course, title="Second"))
    assert outcome(second) == (409, "version_conflict")
    assert grace.get(url).json()["title"] == "First"


def test_only_one_of_two_parallel_updates_wins(grace: TestClient) -> None:
    course = draft(grace)

    def save(number: int) -> int:
        body = update_body(course, title=f"Editor {number}")
        return grace.put(f"{COURSES}/{course['id']}", json=body).status_code

    with ThreadPoolExecutor(6) as pool:
        assert sorted(pool.map(save, range(6))) == [200] + [409] * 5


def test_a_published_course_stays_complete(grace: TestClient) -> None:
    course = draft(grace)
    url = f"{COURSES}/{course['id']}"
    published = grace.post(f"{url}/publish").json()
    response = grace.put(url, json=update_body(published, lessons=[]))
    assert outcome(response) == (409, "course_not_publishable")


def test_invalid_content_names_the_field(grace: TestClient) -> None:
    lesson = DRAFT["lessons"][0]
    foreign = "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11"
    for changes, field, code in (
        ({"category": "unknown"}, "category", "unknown"),
        ({"price_minor": 100001}, "price_minor", "too_large"),
        ({"price_minor": "49"}, "price_minor", "invalid_format"),
        ({"title": "a\0b"}, "title", "invalid_format"),
        ({"lessons": [{**lesson, "id": foreign}]}, "lessons.0.id", "unknown"),
        ({"lessons": [{**lesson, "id": None}]}, "lessons.0.id", "invalid_format"),
        ({"lessons": [{**lesson, "duration_s": 2**31}]}, "lessons.0.duration_s", "too_large"),
    ):
        response = grace.post(COURSES, json={**DRAFT, **changes})
        assert response.status_code == 422, changes
        assert response.json()["errors"] == [{"field": field, "code": code}]


def test_one_lesson_cannot_be_sent_twice(grace: TestClient) -> None:
    course = draft(grace)
    one = course["lessons"][0]
    body = update_body(course, lessons=[one, one])
    response = grace.put(f"{COURSES}/{course['id']}", json=body)
    assert response.json()["errors"] == [{"field": "lessons.1.id", "code": "repeated"}]


def test_a_foreign_course_answers_404(client: TestClient, app: FastAPI) -> None:
    grace = instructor(client, "grace@example.com")
    alan = instructor(new_client(app), "alan@example.com")
    course = draft(grace)
    url = f"{COURSES}/{course['id']}"
    for response in (
        alan.get(url),
        alan.put(url, json=update_body(course)),
        alan.post(f"{url}/publish"),
        alan.post(f"{url}/withdraw"),
    ):
        assert outcome(response) == (404, "not_found")
    assert alan.get(COURSES).json()["items"] == []
    assert grace.get(url).json() == course


def test_learners_and_guests_stay_out(client: TestClient, app: FastAPI) -> None:
    assert outcome(client.get(COURSES)) == (401, "unauthenticated")
    learner = bearer(register(client, "ada@example.com"))
    assert outcome(client.get(COURSES, headers=learner)) == (403, "forbidden")
    assert outcome(client.post(COURSES, headers=learner, json=DRAFT)) == (403, "forbidden")


def test_own_courses_newest_first_in_pages(grace: TestClient) -> None:
    for number in range(3):
        draft(grace, title=f"Course {number}")
    first = grace.get(COURSES, params={"limit": 2}).json()
    assert [x["title"] for x in first["items"]] == ["Course 2", "Course 1"]
    second = grace.get(COURSES, params={"limit": 2, "cursor": first["next_cursor"]}).json()
    assert [x["title"] for x in second["items"]] == ["Course 0"]
    assert second["next_cursor"] is None
