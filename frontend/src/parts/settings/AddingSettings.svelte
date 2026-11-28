<!-- The Settings page's adding section: how titles are added, and where
     they go. -->
<script lang="ts">
  import { Card, Setting, Status, Busy, Notice, Empty, Loading, RowActions, ask, toast } from '@overfin/ui';
  import { get, put, del } from '../../lib/api';
  import type { AddingSettings, Destination } from '../../lib/types-adding';
  import DestinationForm from '../adding/DestinationForm.svelte';
  import '../../styles/adding.css';

  let data = $state<AddingSettings | null>(null);
  let failure = $state('');
  let mode = $state('off');
  let status = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });
  // editing: the destination whose form is open; null for a new one.
  let editing = $state<number | null | undefined>(undefined);

  async function load() {
    try {
      data = await get<AddingSettings>('/api/settings/adding');
      mode = data.mode;
      failure = '';
    } catch (err) {
      failure = (err as Error).message;
    }
  }

  async function save() {
    status = { text: '', kind: '' };
    try {
      await put('/api/settings/adding', { mode });
      status = { text: 'Saved.', kind: 'ok' };
      await load();
    } catch (err) {
      status = { text: (err as Error).message, kind: 'error' };
    }
  }

  async function remove(d: Destination) {
    if (!(await ask(`Remove the destination for ${d.for}?`, { title: 'Remove this destination?', yes: 'Remove', danger: true }))) return;
    try {
      await del(`/api/destinations/${d.index}`);
      toast('Destination removed.');
    } catch (err) {
      toast((err as Error).message, true);
    }
    await load();
  }

  load();
</script>

{#if failure}<Notice warn>{failure}</Notice>{/if}

{#if !data}
  <Loading />
{:else}
<Card title="Adding">
  <Setting label="Adding titles" hint="Off: nothing is added. Dry run only reads: the Adding page says what would be added, nothing is asked of Radarr or Sonarr.">
    {#snippet children(ids)}
      <select bind:value={mode} aria-labelledby={ids.label} aria-describedby={ids.hint}>
        <option value="off">Off</option>
        <option value="dry_run">Dry run</option>
        <option value="on">On</option>
      </select>
    {/snippet}
  </Setting>

  <details class="how">
    <summary>How adding works</summary>
    <p>Overtide decides when to add what, and watches what happens. Radarr and Sonarr do everything else: searching, grabbing, importing, upgrading, new episodes.</p>
    <p>Every 5 minutes, Overtide adds the next titles: what people wished for in Overfin first, in the turns Overfin gives, then Overfin's suggestions, its most valuable first. A film goes to Radarr, a series to Sonarr whole (every season), monitored and tagged "overtide-added" ("overtide-requested" for a wish), with their own search on add. A suggestion Radarr or Sonarr already has is theirs, and skipped; a wish for a title they have without its files has it monitored and searched for. A title that left the libraries isn't suggested again for 6 months.</p>
    <p>At most {data.seriesAtOnce} suggested series are in progress at once: a new one starts only once one is complete (every aired episode has its file) or stopped progressing. A series with no new episode for 7 days (21 with a download stuck in the queue) stopped progressing: it stays when its first season is complete, else it's removed whole, files included, and not taken again for 90 days. A film with nothing found for 7 days stays in Radarr, monitored, which takes it when a release appears. Wishes prevail: a wish goes whatever the day's limit, the series in progress or its folder's share, and counts toward the day, so suggestions get what wishes leave.</p>
    <p>Titles a day are each root folder's, in its disk's settings on the Storage page. Nothing is added to a root folder past its disk's critical threshold, nor a suggestion to one over its share of the disk. Overtide tells Overfin what became of each wish.</p>
  </details>

  {#snippet foot()}
    <Status text={status.text} kind={status.kind} />
    <Busy kind="primary" action={save}>Save</Busy>
  {/snippet}
</Card>

<Card title="Where titles go" description={'A title goes to the first destination of one of Overfin\'s categories it fits, else to its kind\'s "every title". With none for its kind, it goes to the first Radarr or Sonarr, when that one has a single root folder and quality profile.'}>
  <table>
    <thead><tr><th>For</th><th>Service</th><th class="hide-narrow">Root folder</th><th class="hide-narrow">Quality profile</th><th><span class="visually-hidden">Actions</span></th></tr></thead>
    <tbody>
      {#each data.destinations as d (d.index)}
        <tr>
          <td><span class="name">{d.for}</span></td>
          <td>{d.service}</td>
          <td class="muted mono hide-narrow">{d.rootFolder}</td>
          <td class="hide-narrow">{d.profileName}</td>
          <RowActions name={d.for} edit={() => (editing = d.index)} remove={() => remove(d)} />
        </tr>
      {:else}
        <tr><td colspan="5"><Empty>No destination yet.</Empty></td></tr>
      {/each}
    </tbody>
  </table>
  {#snippet foot()}
    <span class="grow"></span>
    <button type="button" onclick={() => (editing = null)}>Add a destination</button>
  {/snippet}
</Card>
{/if}

{#if editing !== undefined}
  <DestinationForm index={editing} saved={() => { toast('Saved.'); load(); }} close={() => (editing = undefined)} />
{/if}
