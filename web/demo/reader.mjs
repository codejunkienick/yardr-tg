// Offline parcel variants, shared by the original bundle and the preview.
export function readerData(detail, lang, ago) {
  const ru = lang === "ru";
  const weighty = {
    ...detail.asks[0],
    weighty: true,
    weight_lines: [
      ru
        ? "Замена удалит локальные теги без возможности восстановления."
        : "Replacing tracks permanently removes their local tags.",
      ru
        ? "Изменения затронут все 24 совпадения."
        : "This applies to all 24 matches.",
    ],
  };
  const second = {
    card_id: "art",
    ask: 4,
    asker: "Library",
    question: ru
      ? "Сохранить текущие обложки альбомов?"
      : "Keep the current album artwork?",
    why: ru
      ? "У восьми альбомов есть свои обложки."
      : "Eight albums have custom covers.",
  };
  const done = (stage) => ({
    stage,
    status: "completed",
    tone: "done",
    duration_sec: 120,
    attempt: 1,
  });
  const sha = "5d012b507dc6b3a23b2890a497d9b0fd14f89be6";
  const children = [
    [
      "mx-201",
      ru ? "Проверить контрольные суммы файлов" : "Verify file checksums",
      "Done",
      "closed",
    ],
    [
      "mx-202",
      ru
        ? "Сохранить пользовательские теги и обложки при повторном импорте всех треков"
        : "Preserve custom track tags and album artwork when importing the same files again",
      "Build",
      "run",
    ],
    [
      "mx-203",
      ru ? "Обновить результаты поиска" : "Refresh search results",
      "Plan",
      "idle",
    ],
  ].map(([id, title, stage, state]) => ({
    id,
    title,
    stage,
    state,
    status: state === "closed" ? "closed" : "open",
  }));
  const media = [
    ["missing", "reference.png", "image/png"],
    ["before", "album-artwork-before-mobile.png", "image/png"],
    ["after", "album-artwork-after-mobile.png", "image/png"],
    ["video", "preview.webm", "video/webm"],
  ].map(([hash, name, type], i) => ({
    hash,
    name,
    type,
    note_seq: i + 12,
    at: ago(12 - i),
    author: "Studio",
  }));
  const work = {
    ...detail,
    asks: [],
    stage: "Review",
    state: "run",
    eta: "8m",
    working: true,
    can_release: true,
    moves: [
      {
        kind: "advance",
        to: "Done",
        label: ru ? "Завершить проверку" : "Finish review",
        terminal: true,
        note_required: true,
      },
    ],
    children,
    stops: [
      ...["Intake", "Plan", "Import", "Match", "Index", "Build"].map(done),
      {
        ...done("Test"),
        tone: "fault",
        error: ru
          ? "Не удалось сохранить теги в 2 из 24 файлов"
          : "Tag preservation failed for 2 of 24 files",
      },
      done("Repair"),
      { ...done("Test"), attempt: 2 },
      {
        stage: "Review",
        attempt: 1,
        status: "current",
        tone: "run",
        model: "Studio",
        route_name: ru ? "Проверка обложек" : "Artwork review",
        notes: [
          {
            author: "Catalog",
            text: ru
              ? "Теги сохранены. Проверяю обложки альбомов."
              : "Tags preserved. Checking album artwork now.",
          },
        ],
      },
      { stage: "Done", attempt: 1, status: "upcoming", terminal: true },
    ],
    head_sha: sha,
    gate: {
      status: "pass",
      exact_head: true,
      sha,
      line: "5d012b5 · import tests · 24 passed, 0 failed",
    },
    expert_review: {
      status: "match",
      verdict: "findings",
      sha,
      author: "Review",
    },
    landing_test: { status: "unknown" },
    commits: [
      { sha: "5d012b5", subject: "Keep custom tags on duplicate tracks" },
      { sha: "3ec112b", subject: "Match audio by checksum" },
    ],
    diff_stat:
      " import/tags.go      | 18 ++++++++++++------\n import/tags_test.go |  9 +++++++++\n 2 files changed, 21 insertions(+), 6 deletions(-)",
    links: [
      {
        kind: "Review",
        source: "Catalog",
        url: "https://example.invalid/review/42",
      },
    ],
    pages: [
      { name: "catalog-preview.html", page_kind: "deck" },
      { name: "album-artwork.html", page_kind: "board" },
    ],
    media,
  };
  return {
    multiple: { ...detail, asks: [weighty, second] },
    defaults: {
      ...detail,
      state: "idle",
      asks: [
        { ...second, default_at: ago(-9) },
        {
          card_id: "format",
          ask: 5,
          question: ru
            ? "Использовать исходный формат аудио?"
            : "Keep the original audio format?",
          answered_at: ago(12),
          default_at: ago(12),
        },
      ],
    },
    work,
    children,
    screen: {
      session: "mx-101-review-2",
      model: "Studio",
      stage: "Review",
      lines: [
        "$ go test ./import -v",
        "=== RUN   TestPreserveArtwork",
        "    fixture: album-with-custom-artwork-and-duplicate-tracks.flac",
        "    comparing 24 tracks",
        "    24 tags preserved",
        "    8 album covers verified",
        "--- PASS: TestPreserveArtwork",
        "PASS",
        "ok    catalog/import    0.42s",
      ].join("\n"),
    },
  };
}
