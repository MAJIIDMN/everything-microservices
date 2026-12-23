import base64
from typing import Any

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from tests.api.seed import add_course, add_instructor

pytestmark = pytest.mark.pg


def titles(client: TestClient, **query: Any) -> list[str]:
    response = client.get("/v1/courses", params=query)
    assert response.status_code == 200, response.text
    return [item["title"] for item in response.json()["items"]]


def test_categories_are_there_from_the_start(client: TestClient) -> None:
    items = client.get("/v1/categories").json()["items"]
    assert {"slug": "programming", "name": "Programming"} in items
    assert [item["name"] for item in items] == sorted(item["name"] for item in items)


def test_a_card_shows_what_the_contract_promises(app: FastAPI, client: TestClient) -> None:
    course = add_course(app, "Python basics", instructor_id=add_instructor(app, "Grace"))
    (card,) = client.get("/v1/courses").json()["items"]
    assert card == {
        "id": str(course.id),
        "slug": course.slug,
        "title": "Python basics",
        "summary": "A course",
        "category": "programming",
        "level": "beginner",
        "price": {"amount_minor": 4900, "currency": "USD"},
        "rating": {"average": None, "count": 0},
        "instructor_name": "Grace",
    }


def test_only_published_courses_are_listed(app: FastAPI, client: TestClient) -> None:
    add_course(app, "Draft", status="draft")
    add_course(app, "Withdrawn", status="withdrawn")
    add_course(app, "Published")
    assert titles(client) == ["Published"]


def test_filter_by_category_level_and_price(app: FastAPI, client: TestClient) -> None:
    add_course(app, "A", category="design", level="beginner", price=1000)
    add_course(app, "B", category="programming", level="advanced", price=2000)
    add_course(app, "C", category="programming", level="beginner", price=3000)
    assert titles(client, category="design") == ["A"]
    assert titles(client, category="unknown") == []
    assert titles(client, level="advanced") == ["B"]
    assert titles(client, max_price_minor=2000, sort="price_asc") == ["A", "B"]
    assert titles(client, max_price_minor=2**80, sort="price_asc") == ["A", "B", "C"]
    assert titles(client, category="programming", level="beginner", max_price_minor=9999) == ["C"]


def test_search_finds_word_forms_in_title_and_summary(app: FastAPI, client: TestClient) -> None:
    add_course(app, "Cooking", summary="Learn to bake")
    add_course(app, "Baking bread")
    add_course(app, "Knitting")
    assert sorted(titles(client, q="baking")) == ["Baking bread", "Cooking"]
    assert titles(client, q="nothing like this") == []


def test_search_survives_operators_and_odd_input(app: FastAPI, client: TestClient) -> None:
    add_course(app, "Baking bread")
    for q in ('"', "a & | ! (", "'; --", "%", "   ", "the", "🥖"):
        assert titles(client, q=q) == []
    assert client.get("/v1/courses", params={"q": "a\0b"}).status_code == 422


def test_sort_orders(app: FastAPI, client: TestClient) -> None:
    add_course(app, "Old cheap good", age_days=3, price=100, rating=4.5)
    add_course(app, "New dear unrated", age_days=1, price=900)
    add_course(app, "Mid mid poor", age_days=2, price=500, rating=2)
    newest = ["New dear unrated", "Mid mid poor", "Old cheap good"]
    assert titles(client) == newest
    assert titles(client, sort="newest") == newest
    assert titles(client, sort="price_asc") == ["Old cheap good", "Mid mid poor", newest[0]]
    assert titles(client, sort="price_desc") == [newest[0], "Mid mid poor", "Old cheap good"]
    assert titles(client, sort="rating") == ["Old cheap good", "Mid mid poor", newest[0]]


def test_relevance_prefers_the_title_and_needs_a_search(app: FastAPI, client: TestClient) -> None:
    add_course(app, "Cooking", summary="Also some bread", age_days=1)
    add_course(app, "Bread", summary="All of it", age_days=2)
    assert titles(client, q="bread", sort="relevance") == ["Bread", "Cooking"]
    assert titles(client, sort="relevance") == ["Cooking", "Bread"]


@pytest.mark.parametrize("sort", ["newest", "rating", "price_asc", "price_desc", "relevance"])
def test_pages_neither_repeat_nor_skip_equal_courses(
    app: FastAPI, client: TestClient, sort: str
) -> None:
    instructor = add_instructor(app)
    for number in range(7):
        rating = [4, 4, 4, None, None, 3, 3][number]
        price = [500, 500, 500, 500, 500, 100, 900][number]
        add_course(app, f"Bread {number}", instructor_id=instructor, price=price, rating=rating)
    query: dict[str, Any] = {"q": "bread", "sort": sort}
    everything = titles(client, **query)
    assert len(everything) == 7

    seen: list[str] = []
    cursor = None
    for _ in range(4):
        page = client.get(
            "/v1/courses", params={**query, "limit": 2, **({"cursor": cursor} if cursor else {})}
        ).json()
        seen += [item["title"] for item in page["items"]]
        cursor = page["next_cursor"]
    assert cursor is None
    assert seen == everything


def test_a_cursor_only_fits_its_own_sort(app: FastAPI, client: TestClient) -> None:
    add_course(app, "A")
    add_course(app, "B")
    cursor = client.get("/v1/courses", params={"limit": 1}).json()["next_cursor"]
    for query in (
        {"cursor": cursor, "sort": "price_asc"},
        {"cursor": "nonsense"},
        {"cursor": "🥖"},
        {"cursor": ""},
        {"cursor": "bnVsbA"},
        {"cursor": base64.urlsafe_b64encode(b"[" * 20_000).decode()},
    ):
        response = client.get("/v1/courses", params=query)
        assert response.status_code == 422, query
        assert response.json()["errors"] == [{"field": "cursor", "code": "invalid_format"}]


def test_a_course_page_outlines_the_lessons(app: FastAPI, client: TestClient) -> None:
    course = add_course(app, lessons=["One", "Two"])
    page = client.get(f"/v1/courses/{course.slug}").json()
    assert page["description"] == "What you will learn"
    assert [(x["position"], x["title"]) for x in page["lessons"]] == [(1, "One"), (2, "Two")]
    assert "Text of One" not in str(page)
    assert page["published_at"].endswith("Z")


def test_drafts_withdrawn_and_unknown_courses_answer_404(app: FastAPI, client: TestClient) -> None:
    draft = add_course(app, status="draft")
    withdrawn = add_course(app, status="withdrawn")
    for slug in (draft.slug, withdrawn.slug, "unknown"):
        response = client.get(f"/v1/courses/{slug}")
        assert (response.status_code, response.json()["code"]) == (404, "not_found")
