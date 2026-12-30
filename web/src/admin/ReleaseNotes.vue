<script setup lang="ts">
import { computed } from 'vue'
import { parseReleaseNotes, safeReleaseLink, type NoteBlock, type NoteSpan } from './releaseNotes'

const props = defineProps<{ body?: string; blocks?: NoteBlock[] }>()

function sanitizeSpan(span: NoteSpan): NoteSpan {
  if (span.kind === 'link') {
    const href = span.href ? safeReleaseLink(span.href) : undefined
    if (href) return { kind: 'link', text: span.text, href }
    return { kind: 'text', text: span.text }
  }
  return span
}

const parsed = computed<NoteBlock[]>(() => {
  if (props.body) return parseReleaseNotes(props.body)
  if (!props.blocks?.length) return []
  return props.blocks.map(b => ({
    ...b,
    spans: b.spans?.map(sanitizeSpan),
    items: b.items?.map(item => item.map(sanitizeSpan)),
  }))
})
</script>

<template>
  <div v-if="parsed.length" class="release-notes">
    <template v-for="(block, idx) in parsed" :key="idx">
      <h3 v-if="block.kind === 'heading' && (block.level ?? 3) <= 3" class="rn-heading">
        <template v-for="(s, si) in block.spans" :key="si">
          <strong v-if="s.kind === 'bold'">{{ s.text }}</strong>
          <em v-else-if="s.kind === 'italic'">{{ s.text }}</em>
          <code v-else-if="s.kind === 'code'">{{ s.text }}</code>
          <a v-else-if="s.kind === 'link' && s.href" :href="s.href" target="_blank" rel="noopener noreferrer">{{ s.text }}</a>
          <template v-else>{{ s.text }}</template>
        </template>
      </h3>
      <h4 v-else-if="block.kind === 'heading'" class="rn-subheading">
        <template v-for="(s, si) in block.spans" :key="si">
          <strong v-if="s.kind === 'bold'">{{ s.text }}</strong>
          <em v-else-if="s.kind === 'italic'">{{ s.text }}</em>
          <code v-else-if="s.kind === 'code'">{{ s.text }}</code>
          <a v-else-if="s.kind === 'link' && s.href" :href="s.href" target="_blank" rel="noopener noreferrer">{{ s.text }}</a>
          <template v-else>{{ s.text }}</template>
        </template>
      </h4>
      <p v-else-if="block.kind === 'paragraph'" class="rn-p">
        <template v-for="(s, si) in block.spans" :key="si">
          <strong v-if="s.kind === 'bold'">{{ s.text }}</strong>
          <em v-else-if="s.kind === 'italic'">{{ s.text }}</em>
          <code v-else-if="s.kind === 'code'">{{ s.text }}</code>
          <a v-else-if="s.kind === 'link' && s.href" :href="s.href" target="_blank" rel="noopener noreferrer">{{ s.text }}</a>
          <template v-else>{{ s.text }}</template>
        </template>
      </p>
      <ul v-else-if="block.kind === 'list'" class="rn-list">
        <li v-for="(item, ii) in block.items" :key="ii">
          <template v-for="(s, si) in item" :key="si">
            <strong v-if="s.kind === 'bold'">{{ s.text }}</strong>
            <em v-else-if="s.kind === 'italic'">{{ s.text }}</em>
            <code v-else-if="s.kind === 'code'">{{ s.text }}</code>
            <a v-else-if="s.kind === 'link' && s.href" :href="s.href" target="_blank" rel="noopener noreferrer">{{ s.text }}</a>
            <template v-else>{{ s.text }}</template>
          </template>
        </li>
      </ul>
      <blockquote v-else-if="block.kind === 'quote'" class="rn-quote">
        <template v-for="(s, si) in block.spans" :key="si">
          <strong v-if="s.kind === 'bold'">{{ s.text }}</strong>
          <em v-else-if="s.kind === 'italic'">{{ s.text }}</em>
          <code v-else-if="s.kind === 'code'">{{ s.text }}</code>
          <a v-else-if="s.kind === 'link' && s.href" :href="s.href" target="_blank" rel="noopener noreferrer">{{ s.text }}</a>
          <template v-else>{{ s.text }}</template>
        </template>
      </blockquote>
      <pre v-else-if="block.kind === 'code'" class="rn-code"><code>{{ block.code }}</code></pre>
      <hr v-else-if="block.kind === 'hr'" class="rn-hr" />
    </template>
  </div>
  <p v-else class="form-help">暂无更新说明。</p>
</template>

<style scoped>
.release-notes {
  display: grid;
  gap: var(--space-sm);
  min-width: 0;
  font: var(--body-small);
  color: var(--text-primary);
  overflow-wrap: anywhere;
}
.rn-heading {
  margin: var(--space-xs) 0 0;
  font: var(--body-strong);
  color: var(--heading);
}
.rn-subheading {
  margin: var(--space-xs) 0 0;
  font: var(--label);
  color: var(--text-secondary);
}
.rn-p { margin: 0 }
.rn-list {
  margin: 0;
  padding-left: 1.25rem;
  display: grid;
  gap: 4px;
}
.rn-quote {
  margin: 0;
  padding: var(--space-xs) var(--space-md);
  border-left: 3px solid var(--border-hover);
  background: var(--well);
  border-radius: 0 var(--radius-control) var(--radius-control) 0;
  color: var(--text-secondary);
}
.rn-code {
  margin: 0;
  padding: var(--space-sm) var(--space-md);
  border-radius: var(--radius-control);
  background: var(--well);
  border: 1px solid var(--border);
  font: var(--code);
  overflow-x: auto;
  max-width: 100%;
}
.release-notes code {
  font: var(--code);
  padding: 1px 5px;
  border-radius: 6px;
  background: var(--well);
}
.rn-code code { padding: 0; background: transparent }
.release-notes a {
  display: inline;
  min-height: 0;
  color: var(--link);
  text-decoration: underline;
}
.rn-hr {
  border: 0;
  border-top: var(--line) solid var(--divider);
  margin: var(--space-xs) 0;
}
</style>
