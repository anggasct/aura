# If Something Happens to You

You can leave part of what Aura holds to people you trust. If you stop answering for a long time, Aura stops, tells those people, and hands the part you chose to them when enough of them work together. The rest of your personal data is then destroyed.

::: warning Server only for now
This release adds the part that runs on your server. The setup screens for the web app and the phone app arrive in a later update, so there is nothing to set up from the apps yet.
:::

## What you choose

- **People:** 2 to 10 people, and how many of them are needed together (at least 2). Each person gets their own printed part. Aura never stores the parts and shows them only once.
- **What they receive:** projects, chats, what Aura remembers, knowledge collections and goals. Things you told Aura to remember go with its memory. What Aura learned from a chat on its own goes only if that chat goes too, even if you confirmed it. Suggestions you have not accepted, and things you removed, said were wrong or that have ended, are not handed over. A change that has not started yet stays behind too: they get what is true on the day of the handover. Saved how-to steps (playbooks) are not handed over. Saved passwords, keys and sign-ins are never included, and anything that looks like one is blanked out in the files.
- **What is destroyed:** the projects, chats, memory, knowledge and goals you did not choose. Meetings, calls, purchases, home history and similar records cannot be handed over at all and are destroyed too. You type `DESTROY` to confirm when something is left out.
- **What stays:** project folders on the computer running Aura, backups, settings, saved sign-ins, your devices and safety records are not touched. Neither are the things you set up to run by themselves (schedules, routines, workflows, home rules) and their run records, which can hold text you typed into them. Delete those yourself if your people should never see them.
- **How long you may be silent:** 14 to 365 days (60 by default). You can also say you are away for up to 180 days.

## What happens when you stop answering

1. Only things you do count as a sign of life: a message to Aura, or a change you make in an app. An app refreshing by itself does not count.
2. After the silent period Aura asks **"Are you there?"** three times, a day apart. Chatting does not answer the question: tap **"I'm here"** in the phone app. Without the app, [answer from the command line](../security/constitution-and-governance.md#trusted-circles-emergency-continuity) on the computer running Aura.
3. With no answer, Aura stops. It writes to the people you chose once a week at most. The messages contain no parts and none of your data.
4. You can start Aura again at any time with your fingerprint or face on your own device. Doing it before the data is destroyed cancels everything and resets the countdown.

While Aura is stopped this way, your home rules for lights, climate and similar comfort devices can keep running if you asked for that. Locks, alarms and devices Aura rates as risky never run. Aura goes by how each device is rated, so check which devices your rules switch. Pressing **Stop** yourself stops those rules too.

## Opening the data

Once Aura has stopped, enough parts sent to the server open the chosen data, which downloads as one `.tar` file. There is no page for your people to type their parts into yet; it arrives with the setup screens. Until then they need someone who can send the parts to `POST /v1/estate/open`, or the backup route below.

Then a **7 day** wait starts. You get an urgent alert every day, and starting Aura again cancels it. When the 7 days pass, what was not chosen is destroyed for good. If Aura was off for more than two days during the wait, an erasure failed, or the data came back from a backup, it warns you again and waits at least 3 more days first.

Ask your people to check that the file arrived and opens. The data can only be downloaded once per wait.

### If the server is gone

A backup and the parts are enough for the text. On a computer that has Aura set up with your configuration file, put each part on its own line in a text file, then run:

```bash
aura estate open --backup ./my-backup --parts ./parts.txt --out ./for-the-family.tar
```

This only reads the backup and saves the chosen data. It does not change or destroy anything. It unpacks a working copy in the computer's temporary folder, which needs room for the database, and removes it when done. If the command is killed half way, delete the `estate-open-*` folder there. Delete `parts.txt` afterwards.

A backup does not contain the files themselves (attachments, pictures, documents). They are read from Aura's data folder, so keep a copy of that folder too.

## Mail to your people

To let Aura write to your people by itself, give it a mail account that does not depend on anything you might lose access to:

```yaml
constitution:
  notice_mail:
    host: smtp.example.com
    port: 465
    username: aura@example.com
    from: aura@example.com
    password_ref: env://AURA_NOTICE_MAIL_PASSWORD
```

Aura checks the account every week and tells you if it stops working. Without it, you tell your people yourself.

## What this cannot do

- It does not erase backups, not even those on the same computer, or files already downloaded. Destroyed data can also remain recoverable from the disk itself by a specialist.
- Anyone who has a backup, your files and enough parts can open the chosen data, even while you are fine. Give the parts to people you trust, and keep them apart from backups.
