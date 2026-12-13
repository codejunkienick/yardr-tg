<script lang="ts">
  // Read-only terminal text shared by the worker and crew readers: plain
  // text, wrapped, bounded, selectable, and following new output only while
  // the reader is already near the bottom. It renders nothing actionable.
  const nearBottomPx = 24;

  let { lines, label }: { lines: string; label: string } = $props();
  let el = $state<HTMLPreElement>();
  let follow = true;

  $effect.pre(() => {
    void lines;
    if (el) follow = el.scrollHeight - el.scrollTop - el.clientHeight <= nearBottomPx;
  });

  $effect(() => {
    void lines;
    if (follow && el) el.scrollTop = el.scrollHeight;
  });
</script>

<section class="term-wrap" aria-label={label}>
  <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
  <!-- biome-ignore lint/a11y/noNoninteractiveTabindex: a bounded scroll region must scroll from the keyboard -->
  <pre class="term-screen" bind:this={el} tabindex="0">{lines}</pre>
</section>

<style>
  .term-wrap { min-width: 0; }

  .term-screen {
    margin: 0;
    font-family: var(--mono);
    font-size: 10.5px;
    line-height: 1.42;
    color: var(--text-2);
    white-space: pre-wrap;
    overflow-wrap: anywhere;
    overflow: auto;
    overscroll-behavior: contain;
    max-height: var(--term-max-height, 220px);
    user-select: text;
    -webkit-user-select: text;
  }

  .term-screen:focus-visible {
    outline: 2px solid var(--focus-ring);
    outline-offset: 2px;
  }
</style>
