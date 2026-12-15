# Jobs and the dashboard

A job is one file going through a library's workflow. Jobs are made when a library is scanned. A worker picks each
job up, converts the file and checks the result. See [Workflows](workflows.md) for what a workflow does, and
[Workers](workers.md) for the machines that do the work.

## Job states

| State | What it means |
|---|---|
| **Waiting** | The job is in the queue, waiting for a worker. |
| **Running** | A worker is converting the file. |
| **Done** | The job finished. The new file was kept, or the original was kept (for example because the new file was not smaller). |
| **Failed** | The job could not finish. Its page says why and what to do next. |
| **Skipped** | There was nothing to do, for example the file is already in the target format. |
| **Stopped** | You cancelled the job. |

Some failures may pass on their own, for example a worker that went away. Those jobs are tried again by themselves:
up to 3 tries, 5 minutes after the first failure and 30 minutes after the second. After the third, the job says "The
automatic tries are used up. Press Retry to try the file again."

## The Jobs list

![The Jobs list](images/jobs.png)

Open **Jobs** in the menu. Jobs are listed newest first. The list shows the newest 100 jobs that match the tab and
the filters.

### Tabs

**All**, **Waiting**, **Running**, **Failed**, **Done** and **Skipped**, each with its count. Stopped jobs show
under **All**.

### Columns

| Column | What it shows |
|---|---|
| **Status** | The job's state. |
| **File** | The file name, with its library, workflow and worker under it. Always shown. |
| **Step** | The step the job is on and its number, or "Waiting for a worker". |
| **Progress** | The percent done while the job runs, otherwise a dash. |
| **When** | "queued 14:02" while waiting; "from 14:05" and the expected finish while running; "took 12 min" when finished. |
| **Result** | For example "41% smaller · 5.9 GB freed", "8% bigger · original kept", or the reason a job failed or was skipped. A count of warnings is added when there are any. |

Press **Columns** to hide or show any column except **File**. Your choice is kept in this browser.

### Filters

![The Jobs list with the filter open](images/jobs-filter.png)

Press **Filter** to narrow the list by:

- **Library** (default **All libraries**)
- **Workflow** (default **All workflows**)
- **Worker** (default **All workers**)
- **From** and **To**, two dates

Each filter you set shows as a chip above the tabs, for example "Library: Movies ×". Press a chip to remove that
filter. The counts on the tabs follow the filters, not the tab you are on. The filters are kept in the page address,
so you can bookmark a filtered list.

Click a row to open that job's page.

## A job's page

![One job's page](images/job-detail.png)

A job opens in a panel over the list. The top shows the file name, the state, the result and, while it runs, the
percent and the time left.

Buttons along the top:

| Button | When it shows | What it does |
|---|---|---|
| **‹** and **›** | Always | Move to the previous or next job in the list, with the same tab and filters. |
| **Retry** | Failed or stopped jobs | Queues the file to try again. A failure that needs a look first (some replace failures) has no Retry. |
| **Run again** | Done or skipped jobs | Asks "Run this file through ... again? The current file is treated as the original." |
| **Move to top** | Waiting jobs | Moves the job to the top of the queue. |
| **Cancel** | Waiting or running jobs | Asks "Stop converting? The original stays as it is." Press **Stop** to confirm. The job becomes **Stopped**. |
| **Download log ▾** | Always | **.txt** downloads the log as a text file. |
| **Copy all** | Always | Copies the whole log. |
| **Open in workflow** | Always | Opens the Workflows list. |

On a phone, the buttons after **Retry** are under **⋯**. Press **Escape** or the close button to go back to the list.

A failed or running job opens on the **Log** tab. Other jobs open on **Summary**.

### Summary

- If the job failed: **Failed at** the step, the reason and what to do next, with a button when there is one.
- If it was skipped: the reason.
- **File**: the **Path**, **Library** and **Workflow**, and a bar with the size before and after.
- **Run**: **State**, **Took**, **Worker**, **Started**, **Finished** and **Attempt**.
- **Result**: **Written to** (the new file), **Written at**, and **Original**. **Original** says one of "Not touched
  yet", "Left where it was", "In the trash until" a date, "Deleted", or that it was put back.
- **On disk now** (only on jobs that replaced the original): open it to check what is at the job's path right now: "The converted file", "The original (put
  back)", "A different file than either" or "No file at this path". **Check again** looks again.
- A table of the steps, each with its outcome (**Done**, **Nothing to do**, **Failed**, **Running**, **Skipped**,
  **Waiting**) and its time.

### Log

The log of the latest attempt.

- **All**, **Info**, **Warnings**, **Errors** and **Details** filter the lines by level, with a count on each.
- **By step** groups the lines under each step, with the step's decision, the values it used and the ffmpeg command
  (with **Copy command**). **As one log** shows every line in order.
- **Search the log** finds text. One button, **Collapse all** or **Expand all**, folds or unfolds every step.
- A list of the steps on the side jumps to each one.
- While the job runs, new lines appear as they come.

If the log is older than the time set in **Settings › Processing › Job logs kept**, it says "The detailed log is no
longer kept. The steps and history are still here."

### Steps

Each step with its outcome and time. **log** opens the Log tab at that step.

### Before and after

The file's facts before and after, grouped under **General**, **Video**, **Audio** and **Subtitles**. Changed rows are
marked. Tick **Changes only** to hide the rest.

### History

Every event in the job's life, with its time: queued, picked up, tries, the result.

## Progress

While a job runs, the dashboard, the job's page and the Jobs list show its progress:

- The percent of the file done. Before the first real number, the job says where it is instead, for example
  "Waiting for a worker" or "Checking the file".
- The time left and the clock time it should be done, for example "4 min left (done about 14:24)".
- The encoder it uses, for example a graphics card's name.

### Two passes

A workflow with **Two passes** converts some files twice: once to measure, once to write (see
[Workflows](workflows.md#advanced)). While that happens the progress says **Pass 1 of 2**, then **Pass 2 of 2**, for
example "Pass 1 of 2 · 4 min left (done about 14:24)".

![A running job showing Pass 1 of 2](images/job-two-passes.png)

The percent covers both passes, so it never goes back: pass 2 starts at 50%. The time left counts both passes too.
In the log, the progress lines of a two-pass encode start with "Pass 1 of 2:" or "Pass 2 of 2:"; other lines don't.

Only the processor's H.264 and HEVC encoders make two separate passes. An NVIDIA card does its passes in one run, and
an Intel card or a card through VA-API makes one pass, so those jobs show no pass count. See
[Graphics cards](hardware.md).

## Cancel and retry

- **Cancel** stops a waiting or running job. The original stays as it is, and the job shows **Stopped before it
  finished.**
- **Retry** queues a failed or stopped job again.
- **Run again** runs a done or skipped file through its workflow again. The current file is treated as the original.

## The dashboard

![The dashboard](images/dashboard.png)

**Dashboard** is the first page. **Scan all** scans every library now. Before you have a library, the five numbers still
show, and the cards below them are replaced by **Add your first library**.

### The numbers at the top

| Number | What it shows |
|---|---|
| **Freed** | Space freed in total, and how much today. |
| **Converted** | Files converted in total, and how many per day lately. |
| **Waiting** | Files waiting, and when the next scan is. |
| **Failed 24 h** | Jobs that failed in the last 24 hours, and their share. |
| **Avg shrink** | How much smaller new files are on average, and how long a GB takes to convert. "No conversions this week" when there were none. |

### Needs attention

Things you should look at, errors first and then the newest, for example an encoder that keeps failing. Some rows have a button that
fixes or re-tests the problem. **failed jobs →** opens the failed jobs.

### Space saved

A bar chart of the last 30 days. Each day shows **Freed** and **In the trash**. Space held by originals in the trash
is not freed until they leave the trash; the card says how much more is freed on which day. The trash total links to
**Settings › Processing**. Hover over a bar to see that day's numbers. **Done jobs** opens the done jobs.

### Files converted

A bar chart of the last 30 days. Each day shows **Done**, **Skipped** and **Failed**. Above it: the total, the files
per day lately, and the last 24 hours' done, skipped and failed. **All jobs** opens the Jobs list.

### Converting now

The jobs running right now, each with its library, worker, start time, step, progress bar, pass, time left and
encoder. Click one to open its log.

### Libraries

Each library with its workflow, its number of files, how many are waiting, how much it saved, and its status.
**libraries →** opens the Libraries page.

On a phone the dashboard, the Jobs list and the job page fit a narrow screen.

![The dashboard on a phone](images/phone-dashboard.png)
![The Jobs list on a phone](images/phone-jobs.png)
![A job on a phone](images/phone-job.png)
