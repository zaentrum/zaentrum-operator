// An admin's first evening with the automations, by mouse and keyboard on the
// real services: make one, draw it, read it as code, publish it, run it, watch
// it, read what it told. No step goes by a route where the page has a button,
// and each wait is for something a person sees. The page's words are the
// test's: what is found is found by role and name, but the drawing's handles
// and connections, which have neither.
import { expect, test, type Locator, type Page } from '@playwright/test';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const OUT = process.env.OUT ?? 'out';
// How many steps stand failed, which the run tries again.
const FAILED = Number(process.env.FAILED ?? '3');
const NAME = 'own.nightly-retry';
const NIGHTLY = readFileSync(join(__dirname, '..', 'nightly.yaml'), 'utf8');

// A flow's code without its layout: where the cards stand is the drawing's own,
// written there as soon as something is let go on the drawing, or tidied.
const withoutLayout = (code: string) => code.replace(/^layout:.*\n?(?:[ \t].*\n?)*/m, '').trimEnd() + '\n';

const said: string[] = []; // what the browser said that a reader of a failed run wants
const offered: Record<string, string[]> = {}; // the values from before a field's button lists

test.afterEach(() => {
  mkdirSync(OUT, { recursive: true });
  writeFileSync(join(OUT, 'browser.txt'), said.join('\n') + '\n');
  writeFileSync(join(OUT, 'offered.json'), JSON.stringify(offered));
});

function listen(page: Page) {
  page.on('pageerror', (e) => said.push(`error: ${e.message}`));
  page.on('console', (m) => void (m.type() === 'error' && said.push(`console: ${m.text()}`)));
  page.on('response', (r) => void (r.status() >= 400 && said.push(`${r.status()} ${r.request().method()} ${r.url()}`)));
}

test('an automation is made, published, run and watched by its pages', async ({ page }) => {
  listen(page);
  mkdirSync(join(OUT, 'pictures'), { recursive: true });

  const heading = page.getByRole('heading', { level: 1 });
  const head = heading.locator('..'); // the heading with the state beside it
  const form = page.getByRole('complementary'); // the form beside the drawing
  const box = (name: string) => form.getByRole('textbox', { name, exact: true });
  const pick = (name: string) => form.getByRole('combobox', { name, exact: true });
  const press = (name: string) => page.getByRole('button', { name, exact: true }).click();
  const palette = (group: string, item: string) =>
    page.getByRole('group', { name: group, exact: true }).getByRole('button', { name: item, exact: true });
  const tab = (name: string) => page.getByRole('tab', { name, exact: true }).click();
  const card = (name: RegExp) => page.getByRole('group', { name });
  const connection = (id: string) => page.locator(`[data-nc-connection="${id}"]`);
  const code = page.getByRole('textbox', { name: 'code', exact: true });
  const saved = () => expect(page.getByText(/^saved \d\d:\d\d$/), 'the draft is saved, without a problem').toBeVisible();

  const picture = async (name: string) => {
    await page.mouse.move(720, 4);
    await page.screenshot({ path: join(OUT, 'pictures', `${name}.png`), animations: 'disabled' });
  };
  const closeForm = async () => {
    if (!(await form.count())) return;
    await form.getByRole('button', { name: 'close', exact: true }).click();
    await expect(form).toHaveCount(0);
  };
  const open = async (which: RegExp, kind: string) => {
    await closeForm();
    await press('all in view');
    await card(which).click();
    await expect(form).toHaveAccessibleName(kind);
  };
  const middle = async (what: Locator) => {
    await what.hover({ trial: true }); // until it stands still
    const b = (await what.boundingBox())!;
    return { x: b.x + b.width / 2, y: b.y + b.height / 2 };
  };
  const drag = async (from: Locator, to: { x: number; y: number }) => {
    await from.hover();
    await page.mouse.down();
    await page.mouse.move(to.x, to.y, { steps: 20 });
    await page.mouse.up();
  };
  // Takes a name: a field of a name is taken once it is left, Enter does that.
  const named = async (field: Locator, name: string) => {
    await field.fill(name);
    await field.press('Enter');
  };
  // The page gives a new start or step an id after its kind or its command; the form gives it nightly.yaml's.
  const added = async (kind: string, given: string, id: string) => {
    await expect(form).toHaveAccessibleName(kind);
    await expect(box('id')).toHaveValue(given);
    await named(box('id'), id);
    await expect(box('id')).toHaveValue(id);
  };
  const values = async (field: string) => {
    await form.getByRole('button', { name: `${field}: value`, exact: true }).click();
    const list = form.getByRole('group', { name: 'steps', exact: true });
    await expect(list, `the values from before offered for ${field}`).toBeVisible();
    offered[field] = await list.getByRole('button').allInnerTexts();
    await page.screenshot({ path: join(OUT, `offered-${field.replaceAll(' ', '-')}.png`), animations: 'disabled' });
    await form.getByRole('button', { name: `${field}: value`, exact: true }).click();
    await expect(list).toHaveCount(0);
  };
  // The settings' tile, from wherever the home page opens.
  const automations = async () => {
    const tile = page.getByRole('link', { name: /^automations\b/ }).or(page.getByRole('button', { name: /^automations\b/ }));
    const settings = page.getByRole('navigation', { name: 'spaces' }).getByRole('link', { name: 'settings', exact: true });
    await expect(settings.or(tile).first(), 'the home page').toBeVisible();
    if (await settings.isVisible()) await settings.click();
    await tile.click();
    await expect(page.getByRole('heading', { level: 1, name: 'automations' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'new', exact: true }), 'the list is read').toBeVisible();
  };

  await test.step('1: signs in, opens the settings, the tile automations: none of its own', async () => {
    await page.goto('/');
    await automations();
    await expect(page.getByRole('row').filter({ hasText: 'own.' })).toHaveCount(0);
  });

  await test.step('2: makes a new one, named nightly retry', async () => {
    await press('new');
    const dialog = page.getByRole('dialog', { name: 'new automation' });
    await dialog.getByRole('textbox', { name: 'title', exact: true }).fill('nightly retry');
    await expect(dialog.getByRole('textbox', { name: 'name', exact: true })).toHaveValue('nightly-retry');
    await dialog.getByRole('button', { name: 'new', exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/portal/automations/${NAME}/edit$`));
    await expect(heading).toHaveText(/nightly retry/);
  });

  // In nightly.yaml's order: the page writes starts and steps in the order they were added.
  await test.step('3: draws the flow of nightly.yaml from nothing', async () => {
    await test.step('a start by the clock, at three', async () => {
      await palette('start', 'schedule').click();
      await added('schedule', 'schedule', 'nightly');
      await form.getByLabel('at', { exact: true }).fill('03:00');
      await expect(form.getByText('0 3 * * *', { exact: true })).toBeVisible();
    });

    await test.step('a start by hand', async () => {
      await palette('start', 'by hand').click();
      await added('by hand', 'hand', 'by-hand');
    });

    await test.step('the command that lists what failed, after the start by hand', async () => {
      await palette('catalog', 'failed').click();
      await added('action', 'failed', 'failed-steps');
      await expect(form.getByText('catalog failed', { exact: true })).toBeVisible();
    });

    await test.step('the start by the clock leads there too, by a drag of its exit', async () => {
      await closeForm();
      await press('all in view');
      await drag(card(/^schedule nightly\b/).locator('[data-exit="next"]'), await middle(card(/^action failed-steps\b/)));
      await expect(connection('nightly:next')).toHaveCount(1);
    });

    await test.step('the choice by how many failed', async () => {
      await open(/^action failed-steps\b/, 'action');
      await palette('flow', 'choice').click();
      await added('choice', 'choose', 'some');
      await values('value');
      await box('value').fill('{failed-steps.failedTotal}');
      await press('cases: new');
      await named(box('name'), 'some');
      await pick('some: value').selectOption({ label: 'at least' });
      await box('at least').fill('1');
    });

    await test.step('the command that tries all again', async () => {
      await palette('catalog', 'retry all').click();
      await added('action', 'retry-all', 'again');
      await expect(form.getByText('catalog retry all', { exact: true })).toBeVisible();
    });

    await test.step('the notice to the admins', async () => {
      await palette('flow', 'notice').click();
      await added('notice', 'tell', 'told');
      await box('title').fill('tried again');
      for (const [line, value] of [['failed steps', '{failed-steps.failedTotal}'], ['tried again', '{again.retried}']]) {
        await press('shows: new');
        await named(box('name').last(), line);
        await box(line).fill(value);
      }
      await values('tried again');
    });

    await test.step('the end, by a drag of the other exit onto nothing', async () => {
      await closeForm();
      await press('all in view');
      const under = await middle(card(/^action again\b/));
      const drawing = (await page.getByRole('region', { name: 'flow', exact: true }).boundingBox())!;
      under.y = Math.min(under.y + 190, drawing.y + drawing.height - 140);
      await drag(card(/^choice some\b/).locator('[data-exit="otherwise"]'), under);
      // The palette is asked: no start stands there.
      await expect(page.getByRole('group', { name: 'start', exact: true })).toHaveCount(0);
      await palette('flow', 'end').click();
      await added('end', 'end', 'none');
      await pick('outcome').selectOption({ label: 'done' });
    });

    await test.step('the remark, at the flow itself', async () => {
      await closeForm();
      await heading.getByRole('button', { name: 'nightly retry' }).click();
      await expect(form).toHaveAccessibleName('flow');
      await box('remark').fill('Every night, what failed is tried again.');
      await closeForm();
    });

    await press('tidy');
    await press('all in view');
    for (const id of ['nightly:next', 'by-hand:next', 'failed-steps:next', 'some:case:some', 'some:otherwise', 'again:next']) {
      await expect(connection(id), `the connection ${id}`).toHaveCount(1);
    }
    await saved();
  });

  await test.step('4: sees it as code: it is nightly.yaml', async () => {
    await tab('code');
    await code.click();
    await page.keyboard.press('ControlOrMeta+a');
    await page.keyboard.press('ControlOrMeta+c');
    const drawn = await page.evaluate(() => navigator.clipboard.readText());
    writeFileSync(join(OUT, 'drawn.yaml'), drawn);
    expect(withoutLayout(drawn), 'the flow drawn by hand, as code, is nightly.yaml').toBe(withoutLayout(NIGHTLY));
  });

  // Twelve hours from the clock (UTC, the platform's zone), so that no run comes due while the test looks.
  const soon = (new Date().getUTCHours() + 12) % 24;
  const hour = soon === 3 ? 4 : soon;
  await test.step('5: changes the hour in the code, and sees it in the form of the start', async () => {
    await code.getByText('cron: 0 3 * * *').click();
    await page.keyboard.press('End');
    for (let i = 0; i < ' * * *'.length; i++) await page.keyboard.press('ArrowLeft');
    await page.keyboard.press('Backspace');
    await page.keyboard.type(String(hour));
    await expect(code.getByText(`cron: 0 ${hour} * * *`)).toBeVisible();
    await tab('drawing');
    await open(/^schedule nightly\b/, 'schedule');
    await expect(form.getByLabel('at', { exact: true })).toHaveValue(`${String(hour).padStart(2, '0')}:00`);
    await expect(form.getByText(`0 ${hour} * * *`, { exact: true })).toBeVisible();
    await saved();
  });

  await test.step('the pictures of the editor', async () => {
    await open(/^choice some\b/, 'choice');
    await press('all in view');
    await picture('step-form');
    await closeForm();
    await tab('both');
    await expect(code).toBeVisible();
    await press('all in view');
    await expect(card(/^action again\b/)).toBeVisible();
    await picture('drawing-and-code');
    await tab('drawing');
  });

  await test.step('6: publishes: reads the question, approves', async () => {
    await expect(page.getByRole('button', { name: 'publish', exact: true })).toBeEnabled();
    await press('publish');
    const question = page.getByRole('dialog', { name: 'publish nightly retry' });
    const starts = question.getByRole('table', { name: 'starts' });
    await expect(starts.getByRole('row').filter({ hasText: `0 ${hour} * * *` })).toContainText('schedule');
    await expect(starts.getByRole('row').filter({ hasText: 'by hand' })).toHaveCount(1);
    const actions = question.getByRole('table', { name: 'actions' });
    for (const command of ['failed', 'retry all']) {
      await expect(actions.getByRole('row').filter({ hasText: command })).toContainText('catalog');
    }
    await question.getByRole('button', { name: 'publish', exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/portal/automations/${NAME}$`));
    await expect(head.getByText('on', { exact: true }), 'the automation is on').toBeVisible();
  });

  let run = '';
  await test.step('7: presses run now, and watches the run on its drawing until it is done', async () => {
    await press('run now');
    await expect(page).toHaveURL(new RegExp(`/portal/automations/${NAME}/runs/[^/]+$`));
    run = page.url();
    await expect(card(/^notice tried again\b/), 'the run is drawn').toBeVisible();
    await expect(head.getByText('done', { exact: true }), 'waiting for the run to be done').toBeVisible({ timeout: 240_000 });
    for (const which of [/^action failed-steps\b/, /^choice some\b/, /^action again\b/, /^notice tried again\b/]) {
      await expect(card(which), 'the card of a step the run went over').toHaveAccessibleName(/, done\b/);
    }
    await expect(card(/^end none\b/)).toHaveAccessibleName(/not reached/);
    await picture('run-done');
  });

  await test.step('8: opens the bell: the notice is there once; opens it, comes to the run', async () => {
    await page.getByRole('button', { name: /^Notices(, \d+ unread)?$/ }).click();
    const told = page.getByRole('dialog', { name: 'Notices' }).getByRole('button').filter({ hasText: NAME });
    await expect(told, 'the notice of the run is in the bell').toHaveCount(1);
    await expect(told).toContainText('tried again');
    await expect(told).toContainText(new RegExp(`failed steps\\s*${FAILED}`));
    await expect(told).toContainText(new RegExp(`tried again\\s*${FAILED}`));
    // Somewhere else first: the notice has to bring the run back.
    await page.getByRole('link', { name: 'zaentrum, home' }).click();
    await expect(page).not.toHaveURL(run);
    await page.getByRole('button', { name: /^Notices(, \d+ unread)?$/ }).click();
    await expect(told).toHaveCount(1);
    await told.click();
    await expect(page).toHaveURL(run);
    await expect(head.getByText('done', { exact: true })).toBeVisible();
  });

  await test.step('9: opens the list: the automation is on, its last run done', async () => {
    await page.getByRole('link', { name: 'zaentrum, home' }).click();
    await automations();
    const row = page.getByRole('row').filter({ hasText: NAME });
    await expect(row).toHaveCount(1);
    await expect(row.getByText('on', { exact: true })).toBeVisible();
    await expect(row.getByText('done', { exact: true })).toBeVisible();
    await picture('list-on');
  });
});
