<script lang="ts">
  let { tone }: { tone?: string } = $props();
</script>

<i class={["dot", tone]} aria-hidden="true"></i>

<style>
  .dot {
    width: 8px;
    height: 8px;
    border-radius: 50%;
    display: inline-block;
    flex-shrink: 0;
    background: #5A6068;
  }

  .dot.run {
    background: var(--run);
    box-shadow: 0 0 0 3px rgba(76, 195, 138, 0.18);
  }

  .dot.wait {
    background: var(--wait);
    box-shadow: 0 0 0 3px rgba(211, 96, 47, 0.18);
  }

  .dot.fault {
    background: var(--fault);
    box-shadow: 0 0 0 3px rgba(229, 103, 90, 0.18);
  }
</style>
