import assert from "node:assert/strict";
import { test } from "node:test";
import { DEMO_PEOPLE, cropPath } from "./faces.mjs";

test("cropPath matches the server's crop layout (internal/faces/crops.go)", () => {
  assert.equal(cropPath("/t", 1), "/t/faces/01/1.jpg");
  assert.equal(cropPath("/t", 258), "/t/faces/02/258.jpg");
  assert.equal(cropPath("/t", 255), "/t/faces/ff/255.jpg");
});

test("demo people satisfy the face_appearances constraints", () => {
  for (const person of DEMO_PEOPLE) {
    for (const face of person.faces) {
      // ASSIGNED exactly when assigned_by is set; a proposal targets a named person.
      assert.equal(face.state === "ASSIGNED", Boolean(face.by), `${face.file} ${face.state}`);
      if (face.state === "NEEDS_REVIEW") assert.ok(person.name, `${face.file} proposed for an unnamed person`);
      if (face.state === "UNNAMED") assert.equal(person.name, null);
      assert.ok(face.frames >= 1 && face.first <= face.best && face.best <= face.last);
    }
    // Unnamed people are listed only from two faces up (minAppearances default).
    if (!person.name) assert.ok(person.faces.length >= 2);
  }
});
