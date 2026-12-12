# Adopters

Organizations and projects using or evaluating Trajectory IR in a meaningful
way (production, staging, or active design partnership).

## How to be listed

Open a PR adding a row, or ask a maintainer. Include:

- Organization or project name
- Contact (optional public)
- How you use Trajectory IR (brief)
- Production / evaluation

## Current entries

| Organization / project | Contact | Status | Use |
|------------------------|---------|--------|-----|
| Back To The Points (BTTP) | ayushp@backtothepoints.com | Production, evaluation | Keeps AI agents on track and resumable while parsing credit card statements from the web |

### Back To The Points (BTTP)

BTTP uses Trajectory IR in its pipeline for parsing credit card statements
from the web.

- **Staying on task.** Statement parsing is long and multi-step, and agents
  (including Claude) tend to drift partway through. The recorded trajectory
  keeps the agent on its path.
- **Recovery.** When a run hits its token limit or crashes, the agent resumes
  from where it stopped instead of starting over. This matters in production,
  where the parsing pipeline does not always run cleanly.
- **Evaluation.** The trajectory gives BTTP crash and resume timings, and
  continuing a long session in a fresh conversation from the trajectory saves
  a significant number of tokens compared with replaying the full history.

## Early interest / design partners

| Name or team | Notes |
|--------------|--------|
| *Open* | Maintainers welcome design-partner conversations via GitHub issues |

> Empty adopters lists are honest. Do not invent production users for CNCF
> applications. Replace the placeholder rows when real adopters consent to be
> named.
