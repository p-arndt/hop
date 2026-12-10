Saving a file over SFTP no longer leaves its content briefly readable by other users on the server: the temp file is private before anything is written, and keeps the original's owner
