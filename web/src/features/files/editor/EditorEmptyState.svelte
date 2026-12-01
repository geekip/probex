<script lang="ts">
  import type { CircleAlert } from '@lucide/svelte';
  import type { Snippet } from 'svelte';

  let {
    icon: Icon,
    message,
    role,
    tone,
    spinning = false,
    children,
  }: {
    icon: typeof CircleAlert;
    message: string;
    role?: 'alert' | 'status';
    tone?: 'error' | 'warning';
    spinning?: boolean;
    children?: Snippet;
  } = $props();
</script>

<div
  class="editor-empty-state"
  data-tone={tone ?? (role === 'alert' ? 'error' : undefined)}
>
  <Icon
    size={42}
    strokeWidth={1.25}
    class={spinning ? 'spin' : undefined}
    aria-hidden="true"
  />
  <p {role}>{message}</p>
  {#if children}
    <div class="editor-empty-actions">
      {@render children()}
    </div>
  {/if}
</div>
