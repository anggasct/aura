# If Something Happens to You

You can leave part of what Aura holds to people you trust. If you stop answering for a long time, Aura stops, tells those people, and hands the part you chose to them when enough of them work together. Everything you did not choose is destroyed.

::: warning Server only for now
This release adds the part that runs on your server. The setup screens for the web app and the phone app arrive in a later update, so there is nothing to set up from the apps yet.
:::

## What you choose

- **People:** 2 to 10 people, and how many of them are needed together (at least 2). Each person gets their own printed part. Aura never stores the parts and shows them only once.
- **What they receive:** projects, chats, what Aura remembers, knowledge collections and goals. Saved passwords, keys and sign-ins are never included, and anything that looks like one is blanked out in the files.
- **What is destroyed:** everything you did not choose. Meetings, calls, purchases, home history and similar records cannot be handed over at all. You type `DESTROY` to confirm when something is left out.
- **What stays:** project folders on the computer running Aura, settings, saved sign-ins and your devices are not touched.
- **How long you may be silent:** 14 to 365 days (60 by default). You can also say you are away for up to 180 days.

## What happens when you stop answering

1. Only things you do count as a sign of life: a message to Aura, or a change you make in an app. An app refreshing by itself does not count.
2. After the silent period Aura asks **"Are you there?"** three times, a day apart.
3. With no answer, Aura stops. It writes to the people you chose once a week at most. The messages contain no parts and none of your data.
4. You can start Aura again at any time. That resets the countdown.

While Aura is stopped this way, your home rules for lights, climate and similar comfort devices can keep running if you asked for that. Locks, alarms and anything risky never run. Pressing **Stop** yourself stops those rules too.

## Opening the data

Once Aura has stopped, the people you chose bring enough parts to the server. The chosen data downloads as one `.tar` file.

Then a **7 day** wait starts. You get an urgent alert every day, and starting Aura again cancels it. When the 7 days pass, everything that was not chosen is destroyed for good.

### If the server is gone

A backup and the parts are enough. On a computer that has Aura and the folder with your files, put each part on its own line in a text file, then run:

```bash
aura estate open --backup ./my-backup --parts ./parts.txt --out ./for-the-family.tar
```

This only reads the backup and saves the chosen data. It does not change or destroy anything. Delete `parts.txt` afterwards.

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

- It cannot reach backups on unplugged drives or files already downloaded. Those stay as they are.
- Anyone who has a backup, your files and enough parts can open the chosen data, even while you are fine. Give the parts to people you trust, and keep them apart from backups.
