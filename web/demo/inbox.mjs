export function inboxData(ru, ago) {
  const ask = {
    key: "ask",
    kind: "ask",
    origin: "internal",
    at: ago(18),
    sender: "Catalog",
    bead: "mx-101",
    card_id: "demo-card",
    title: ru
      ? "Повторный импорт композиций из каталога дистрибьютора"
      : "Duplicate tracks on import",
    excerpt: ru
      ? "Как поступить, если композиция уже есть в медиатеке? Сохранить обе версии или обновить сведения о записи?"
      : "What should happen when a track is already in the library? Keep both versions or update the recording?",
  };
  const peer = ru ? "координатор-релизов@север" : "press@nord";
  const messages = [
    {
      seq: "31",
      pages: [{ name: "covers.html", page_kind: "board" }],
      at: ago(24),
      from: peer,
      to: "Studio",
      origin: "external",
      from_a: true,
      excerpt: ru
        ? "Какая обложка пойдёт в печать?"
        : "Which cover goes to print?",
    },
    {
      seq: "33",
      at: ago(14),
      from: "Studio",
      to: peer,
      origin: "internal",
      from_a: false,
      reply_to: "31",
      excerpt: ru
        ? "Синяя, с белой надписью."
        : "The blue one with white lettering.",
    },
    {
      seq: "37",
      at: ago(6),
      from: peer,
      to: "Studio",
      origin: "external",
      from_a: true,
      as: ru ? "арт-директор" : "artwork",
      excerpt: ru
        ? "Отправлю пробный оттиск утром."
        : "I’ll send a proof in the morning.",
    },
    {
      seq: "38",
      at: ago(5),
      from: "Studio",
      to: peer,
      origin: "internal",
      from_a: false,
      hidden: true,
      reply_unavailable: true,
    },
  ];
  const topic = {
    key: "topic",
    kind: "topic",
    origin: "external",
    at: ago(6),
    sender: peer,
    excerpt: messages[2].excerpt,
    topic: { a: peer, b: "Studio", messages: messages.slice(0, 3), count: 3 },
  };
  const hook = (key, source, kind, state, title, min) => ({
    key,
    kind: "hook",
    origin: "external",
    at: ago(min),
    source,
    receiver_key: key,
    thread: { title, count: 2 },
    deliveries: [
      {
        key: "1",
        at: ago(min + 7),
        kind,
        state:
          kind === "alert"
            ? "firing (warning)"
            : kind === "check_run"
              ? "in_progress"
              : "commented",
        author: "Mira",
      },
      {
        key: "2",
        at: ago(min),
        kind,
        state,
        author: "Mira",
        excerpt: ru ? "Обновление каталога релизов" : "Release catalog update",
      },
    ],
  });
  const check = hook(
    "checks",
    "gh-webhook",
    "check_run",
    "completed/success",
    ru ? "Проверки перед публикацией" : "Pre-release checks",
    3,
  );
  const review = hook(
    "review",
    "forgejo",
    "pull_request_review",
    "changes_requested",
    ru ? "Экспорт списка воспроизведения" : "Playlist export",
    30,
  );
  const alert = hook(
    "alert",
    "homelab-alerts",
    "alert",
    "resolved (warning)",
    ru ? "Очередь обработки звука" : "Audio processing queue",
    42,
  );
  const mail = {
    key: "mail",
    kind: "mail",
    origin: "internal",
    sender: "Studio",
    to: "Catalog",
    at: ago(12),
    excerpt: ru
      ? "Проверьте имена авторов на новой обложке перед отправкой дистрибьютору."
      : "Please check the credits on the new artwork before we send it to the distributor.",
  };
  const mine = {
    items: [
      ask,
      check,
      topic,
      mail,
      review,
      alert,
      {
        key: "peer",
        kind: "peer",
        origin: "external",
        at: ago(45),
        sender: ru ? "издательский-отдел@восток" : "licensing@east",
        excerpt: ru
          ? "Проверьте условия публикации сборника перед отправкой в магазины."
          : "Please check the licensing terms before distribution.",
      },
      {
        ...ask,
        key: "default",
        card_id: "second",
        title: ru ? "День публикации" : "Release date",
        default_at: ago(-30),
        at: ago(49),
      },
    ],
    sources: [check, review, alert]
      .map(({ key, source }, i) => ({
        key,
        source,
        status: ["refused", "accepted", "blocked"][i],
        accepted_at: ago(30 + i),
        refused_at: i === 1 ? undefined : ago(1 + i),
      }))
      .concat({ key: "other", source: "Radio", status: "unknown" }),
    limited: [],
    unavailable: [],
  };
  return {
    mine,
    crew: {
      items: [
        {
          ...topic,
          at: ago(5),
          sender: "Studio",
          excerpt: "",
          hidden: true,
          topic: { ...topic.topic, messages, count: 4, clipped: true },
        },
        mail,
      ],
      limited: [],
      unavailable: [],
    },
  };
}
