from concurrent.futures import ThreadPoolExecutor
from typing import Any
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

from market.models import Course
from tests.api.helpers import bearer, outcome, register
from tests.api.shop import Shop, own
from tests.conftest import new_client

pytestmark = pytest.mark.pg


def review(client: TestClient, course: Course, rating: int = 5, body: str = "Good") -> Any:
    return client.post(f"/v1/courses/{course.id}/reviews", json={"rating": rating, "body": body})


def lesson_url(course: Course, lesson_id: object) -> str:
    return f"/v1/library/{course.id}/lessons/{lesson_id}/completion"


def test_the_library_holds_bought_courses_newest_first(shop: Shop) -> None:
    ada = shop.learner()
    assert ada.get("/v1/library").json() == {"items": [], "next_cursor": None}
    first, second, third = (shop.course(title) for title in ("First", "Second", "Third"))
    own(shop, ada, first)
    own(shop, ada, second, third)

    pages = []
    cursor: dict[str, str] = {}
    for _ in range(3):
        page = ada.get("/v1/library", params={"limit": 1, **cursor}).json()
        pages += page["items"]
        cursor = {"cursor": page["next_cursor"]}
    assert page["next_cursor"] is None
    assert {item["title"] for item in pages[:2]} == {"Second", "Third"}
    assert pages[2]["course_id"] == str(first.id)
    assert pages[2]["progress"] == {"completed_lessons": 0, "total_lessons": 2}


def test_studying_a_course(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course(lessons=["One", "Two"])
    own(shop, ada, course)
    owned = ada.get(f"/v1/library/{course.id}").json()
    assert [(x["position"], x["title"], x["body"], x["completed"]) for x in owned["lessons"]] == [
        (1, "One", "Text of One", False),
        (2, "Two", "Text of Two", False),
    ]
    assert owned["own_review"] is None

    url = lesson_url(course, owned["lessons"][1]["id"])
    done = {"completed_lessons": 1, "total_lessons": 2}
    assert ada.put(url).json() == done
    assert ada.put(url).json() == done
    owned = ada.get(f"/v1/library/{course.id}").json()
    assert ([x["completed"] for x in owned["lessons"]], owned["progress"]) == ([False, True], done)
    assert ada.get("/v1/library").json()["items"][0]["progress"] == done

    open_again = {"completed_lessons": 0, "total_lessons": 2}
    assert ada.delete(url).json() == open_again
    assert ada.delete(url).json() == open_again


def test_progress_belongs_to_one_learner(shop: Shop) -> None:
    course = shop.course()
    ada, bob = shop.learner("ada"), shop.learner("bob")
    own(shop, ada, course)
    own(shop, bob, course)
    ada.put(lesson_url(course, course.lessons[0].id))
    assert bob.get("/v1/library").json()["items"][0]["progress"]["completed_lessons"] == 0


def test_courses_and_lessons_of_others_do_not_exist(shop: Shop) -> None:
    ada = shop.learner()
    mine, other = shop.course("Mine"), shop.course("Other")
    own(shop, ada, mine)
    lesson = other.lessons[0].id
    for response in (
        ada.get(f"/v1/library/{other.id}"),
        ada.get(f"/v1/library/{uuid4()}"),
        ada.put(lesson_url(other, lesson)),
        ada.put(lesson_url(mine, lesson)),
        ada.delete(lesson_url(mine, lesson)),
    ):
        assert outcome(response) == (404, "not_found")
    assert outcome(new_client(shop.app).get("/v1/library")) == (401, "unauthenticated")


def test_owners_keep_a_withdrawn_course(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    own(shop, ada, course)
    shop.change(course, status="withdrawn")
    assert ada.get(f"/v1/library/{course.id}").status_code == 200
    assert review(ada, course).status_code == 201


def test_a_refund_empties_the_library(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = own(shop, ada, course)
    ada.post(f"/v1/orders/{order['id']}/refund", json={"reason": "Not for me"})
    assert ada.get(f"/v1/library/{course.id}").status_code == 200
    shop.work()
    shop.wait(1)
    assert ada.get("/v1/library").json()["items"] == []
    assert outcome(ada.get(f"/v1/library/{course.id}")) == (404, "not_found")
    assert outcome(ada.put(lesson_url(course, course.lessons[0].id))) == (404, "not_found")
    assert outcome(review(ada, course)) == (403, "forbidden")


def test_only_owners_review_a_course(shop: Shop) -> None:
    ada = shop.learner()
    course, draft = shop.course(), shop.course(status="draft")
    assert outcome(review(ada, course)) == (403, "forbidden")
    assert outcome(review(ada, draft)) == (404, "not_found")
    assert outcome(review(new_client(shop.app), course)) == (401, "unauthenticated")
    own(shop, ada, course)
    for rating in (0, 6, 4.5):
        response = ada.post(
            f"/v1/courses/{course.id}/reviews", json={"rating": rating, "body": "x"}
        )
        assert outcome(response) == (422, "validation_failed")


def test_a_review_changes_the_rating_and_is_written_once(shop: Shop) -> None:
    course = shop.course()
    ada, bob = shop.learner("ada"), shop.learner("bob")
    own(shop, ada, course)
    own(shop, bob, course)
    first = review(ada, course, 5, "Great")
    assert first.status_code == 201
    assert (first.json()["author_name"], first.json()["rating"]) == ("ada", 5)
    assert outcome(review(ada, course, 1)) == (409, "already_reviewed")
    page = ada.get(f"/v1/courses/{course.slug}").json()
    assert page["rating"] == {"average": 5, "count": 1}

    second = review(bob, course, 2, "Meh").json()
    page = ada.get(f"/v1/courses/{course.slug}").json()
    assert page["rating"] == {"average": 3.5, "count": 2}
    assert ada.get(f"/v1/library/{course.id}").json()["own_review"] == first.json()

    url = f"/v1/courses/{course.id}/reviews"
    newest = ada.get(url, params={"limit": 1}).json()
    assert newest["items"] == [second]
    older = ada.get(url, params={"limit": 1, "cursor": newest["next_cursor"]}).json()
    assert older == {"items": [first.json()], "next_cursor": None}


def test_parallel_reviews_all_count(shop: Shop) -> None:
    course = shop.course()
    learners = [shop.learner(f"learner{n}") for n in range(5)]
    for learner in learners:
        own(shop, learner, course)
    with ThreadPoolExecutor(10) as pool:
        answers = list(
            pool.map(lambda n: review(learners[n % 5], course, n % 5 + 1).status_code, range(10))
        )
    assert sorted(answers) == [201] * 5 + [409] * 5
    page = learners[0].get(f"/v1/courses/{course.slug}").json()
    assert page["rating"] == {"average": 3, "count": 5}


def test_reviews_of_hidden_courses_answer_404(shop: Shop) -> None:
    guest = new_client(shop.app)
    for course_id in (shop.course(status="draft").id, uuid4()):
        response = guest.get(f"/v1/courses/{course_id}/reviews")
        assert outcome(response) == (404, "not_found")


def test_an_edit_keeps_the_progress(shop: Shop) -> None:
    grace = new_client(shop.app)
    session = register(grace, "grace@example.com", role="instructor")
    grace.headers.update(bearer(session))
    course = shop.course(instructor_id=session["user"]["id"], lessons=["One", "Two"])
    ada = shop.learner()
    own(shop, ada, course)
    ada.put(lesson_url(course, course.lessons[0].id))
    ada.put(lesson_url(course, course.lessons[1].id))

    url = f"/v1/instructor/courses/{course.id}"
    sent = grace.get(url).json()
    fields = ("title", "summary", "description", "category", "level", "version")
    body = {**{name: sent[name] for name in fields}, "price_minor": 4900}
    new = {"title": "New", "body": "New", "duration_s": 1}
    assert grace.put(url, json={**body, "lessons": [new, sent["lessons"][0]]}).status_code == 200

    owned = ada.get(f"/v1/library/{course.id}").json()
    assert [(x["title"], x["completed"]) for x in owned["lessons"]] == [
        ("New", False),
        ("One", True),
    ]
    assert owned["progress"] == {"completed_lessons": 1, "total_lessons": 2}
